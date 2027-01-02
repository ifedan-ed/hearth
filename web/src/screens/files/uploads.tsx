// The uploader that Files and Home share: files, whole folders (picked or
// dropped, empty sub-folders too) and the downloads from links, in one
// panel.
//
// - A queue sends four files at a time, large ones in chunks that resume
//   where they stopped (upload.ts); each can be cancelled and a failed
//   one sent again.
// - A folder, or more than a handful of files, is one batch: one row with
//   its count, bytes and bar, Cancel for all of it and Retry for what
//   failed, never a row per file (a folder of 10,000 files would be
//   10,000 rows).
// - A dropped folder is walked as it is sent: its top names are known at
//   once (they are what may clash), the rest is read a directory at a
//   time and queued in slices, so a large folder neither freezes the page
//   nor waits to be read whole before the first file goes up. Folders are
//   made once each, before the files in them (one request a folder, and
//   never twice).
// - A name already in the folder is asked about once for the whole upload:
//   keep both, merge (folders) or replace (files), or skip.
// - The panel redraws at most five times a second whatever the number of
//   files, and the folder on screen is read again at most once a second.
import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { ApiError } from '../../api/client'
import { holdPage } from '../../lib/stale'
import { Icon } from '../../ui/icons'
import { Button, Dialog, IconButton, toast } from '../../ui/ui'
import type { Captured, DirHandle } from './dropcapture'
import { filesApi, type Item } from './fapi'
import { join, parent, size } from './paths'
import { uniqueName } from './names'
import { uploadFile } from './upload'
import { clearLinks, linkActive, linkName, useLinkUploads, type LinkUpload } from './links'
import { Bar, stateWords, StopQuestion } from './linkrow'
import { archivesApi } from './archives/api'
import { active as archiveActive, forget as forgetArchives, type ArchiveJob } from './archives/jobs'
import './uploads.css'

/** A file to send, with its path inside what was picked ("Folder/sub/a.txt"). */
export type Picked = { file: File; rel: string }

export type Job = {
  key: number
  file: File
  dest: string // the full path it goes to
  overwrite: boolean
  sent: number
  state: 'waiting' | 'sending' | 'done' | 'failed' | 'cancelled'
  error?: string
  // lost: it failed without a network, and goes on once there is one.
  lost?: boolean
  ctl: AbortController
  batch?: number
}

/** A folder (or many files) sent together, shown as one row. */
export type Batch = {
  id: number
  name: string
  // walking: the dropped folder is still being read (more files may come).
  walking: boolean
  // unread: files and folders of it that could not be read or made, so
  // were never queued.
  unread: number
  ctl: AbortController
}

// AT_ONCE files go up together; REDRAW_MS and RELOAD_MS bound the panel's
// redraws and the folder's reloads; SLICE files of a walked folder are
// queued at a time.
const AT_ONCE = 4
const REDRAW_MS = 200
const RELOAD_MS = 1000
const SLICE = 200
// LOOSE: more files than this, picked without a folder, are a batch too.
const LOOSE = 10

const active = (j: Job) => j.state === 'sending' || j.state === 'waiting'

/** A throttle: run fn at most every ms, the last call always honoured. */
function throttled(fn: () => void, ms: number) {
  let timer: ReturnType<typeof setTimeout> | undefined
  let last = 0
  return () => {
    if (timer) return
    const wait = Math.max(0, last + ms - Date.now())
    timer = setTimeout(() => { timer = undefined; last = Date.now(); fn() }, wait)
  }
}

// useUploads runs the queue; onDone hears (at most once a second) that
// files landed, so the folder on screen reloads.
export function useUploads(onDone: () => void) {
  // A job that finishes calls the onDone of now, not of when it started:
  // the person may have opened another folder meanwhile.
  const done = useRef(onDone)
  useEffect(() => { done.current = onDone }, [onDone])
  const landed = useMemo(() => throttled(() => done.current(), RELOAD_MS), [])
  // The jobs and batches live in refs (thousands of them); a version
  // counter, bumped at most every REDRAW_MS, redraws the panel.
  const jobs = useRef(new Map<number, Job>())
  const batches = useRef(new Map<number, Batch>())
  const [version, setVersion] = useState(0)
  // shown: the screen with the panel is open. Its uploads go on when it is
  // left: the page is held until they are done (the browser asks before it
  // is closed, and a newer build waits), and what failed is then said.
  const shown = useRef(true)
  useEffect(() => { shown.current = true; return () => { shown.current = false } }, [])
  const release = useRef<(() => void) | null>(null)
  const redraw = useMemo(() => {
    const busy = () => [...jobs.current.values()].some(active) || [...batches.current.values()].some((b) => b.walking)
    return throttled(() => {
      setVersion((v) => v + 1)
      if (busy()) release.current ??= holdPage(busy, true)
      else if (release.current) {
        release.current()
        release.current = null
        const failed = [...jobs.current.values()].filter((j) => j.state === 'failed').length + [...batches.current.values()].reduce((n, b) => n + b.unread, 0)
        if (!shown.current && failed) toast(failed === 1 ? '1 file was not uploaded' : `${failed.toLocaleString()} files were not uploaded`)
      }
    }, REDRAW_MS)
  }, [])
  const running = useRef(0)
  const queue = useRef<Job[]>([])
  const made = useRef(new Map<string, Promise<void>>())
  const seq = useRef(0)

  const update = (j: Job, patch: Partial<Job>) => {
    Object.assign(j, patch)
    redraw()
  }

  // ensureDir makes a folder and those above it, once each ("already
  // there" is fine); concurrent files of one folder wait on one request.
  const ensureDir = useCallback((dir: string): Promise<void> => {
    if (dir === '/') return Promise.resolve()
    let p = made.current.get(dir)
    if (!p) {
      p = ensureDir(parent(dir)).then(() => filesApi.mkdir(dir).then(() => {}, (e) => {
        if (!(e instanceof ApiError && e.status === 409)) throw e
      }))
      // A failure is not remembered: the next file tries again.
      p.catch(() => made.current.delete(dir))
      made.current.set(dir, p)
    }
    return p
  }, [])

  const pump = useCallback(() => {
    while (running.current < AT_ONCE && queue.current.length) {
      const job = queue.current.shift()!
      if (job.ctl.signal.aborted) continue
      running.current++
      update(job, { state: 'sending', error: undefined })
      // This run's controller: a Retry gives the job a new one, and this
      // run, ending late, must not write over the new run's state.
      const ctl = job.ctl
      const mine = (patch: Partial<Job>) => { if (job.ctl === ctl) update(job, patch) }
      ;(async () => {
        try {
          await ensureDir(parent(job.dest))
          await uploadFile(job.file, job.dest, {
            overwrite: job.overwrite, signal: ctl.signal, onProgress: (sent) => mine({ sent }),
          })
          mine({ state: 'done', sent: job.file.size })
          landed()
        } catch (e) {
          if (ctl.signal.aborted) mine({ state: 'cancelled' })
          else mine({ state: 'failed', error: e instanceof ApiError ? e.message : 'Failed', lost: !navigator.onLine })
        } finally {
          running.current--
          pump()
        }
      })()
    }
  }, [ensureDir, landed])

  /** Forget what ended, before a new upload's rows come. */
  const tidy = () => {
    if ([...jobs.current.values()].some(active) || [...batches.current.values()].some((b) => b.walking)) return
    jobs.current.clear()
    batches.current.clear()
    // A folder made then may be deleted or moved since.
    made.current.clear()
  }

  // add queues files: each with the folder it goes to and its name there.
  const add = useCallback((items: { file: File; dir: string; name: string; overwrite: boolean }[], batch?: number) => {
    const signal = batch ? batches.current.get(batch)?.ctl.signal : undefined
    for (const it of items) {
      const ctl = new AbortController()
      signal?.addEventListener('abort', () => ctl.abort(), { once: true })
      const j: Job = { key: ++seq.current, file: it.file, dest: join(it.dir, it.name), overwrite: it.overwrite, sent: 0, state: 'waiting', ctl, batch }
      jobs.current.set(j.key, j)
      queue.current.push(j)
    }
    redraw()
    pump()
  }, [pump, redraw])

  /** A new batch's id. */
  const startBatch = useCallback((name: string) => {
    tidy()
    const b: Batch = { id: ++seq.current, name, walking: true, unread: 0, ctl: new AbortController() }
    batches.current.set(b.id, b)
    redraw()
    return b
  }, [redraw])

  const endWalk = (b: Batch) => { b.walking = false; redraw() }

  const cancel = (job: Job) => {
    job.ctl.abort()
    queue.current = queue.current.filter((j) => j.key !== job.key)
    update(job, { state: 'cancelled' })
  }

  // cancelBatch stops a batch: its walk, its queued files, those going up.
  const cancelBatch = (b: Batch) => {
    b.ctl.abort()
    b.walking = false
    queue.current = queue.current.filter((j) => j.batch !== b.id)
    for (const j of jobs.current.values()) if (j.batch === b.id && active(j)) { j.ctl.abort(); j.state = 'cancelled' }
    redraw()
  }

  const retry = (job: Job) => {
    Object.assign(job, { ctl: new AbortController(), state: 'waiting', error: undefined })
    queue.current.push(job)
    redraw()
    pump()
  }

  useEffect(() => {
    const on = () => { for (const j of jobs.current.values()) if (j.state === 'failed' && j.lost) retry(j) }
    addEventListener('online', on)
    return () => removeEventListener('online', on)
  })

  // retryBatch sends a batch's failed files again (each resumes).
  const retryBatch = (b: Batch) => {
    if (b.ctl.signal.aborted) b.ctl = new AbortController()
    for (const j of jobs.current.values()) {
      if (j.batch === b.id && (j.state === 'failed' || j.state === 'cancelled')) {
        const ctl = new AbortController()
        b.ctl.signal.addEventListener('abort', () => ctl.abort(), { once: true })
        Object.assign(j, { ctl, state: 'waiting', error: undefined })
        queue.current.push(j)
      }
    }
    redraw()
    pump()
  }

  const clear = () => {
    for (const [k, j] of jobs.current) if (!active(j)) jobs.current.delete(k)
    for (const [id, b] of batches.current) if (!b.walking && ![...jobs.current.values()].some((j) => j.batch === id)) batches.current.delete(id)
    redraw()
  }

  return { version, jobs, batches, add, startBatch, endWalk, ensureDir, cancel, cancelBatch, retry, retryBatch, clear, tidy }
}

export type Uploads = ReturnType<typeof useUploads>

// ------------------------------------------------------------- sources --

/**
 * What one upload brings: the names at its top (what may clash with the
 * folder it goes into, known at once) and a walk that hands over its
 * folders and files a slice at a time (empty folders too). What cannot be
 * read is counted (unread) and the walk goes on.
 */
type Take = (files: Picked[], dirs: string[], unread?: number) => void
export type Source = {
  tops: { name: string; dir: boolean }[]
  walk: (take: Take, signal: AbortSignal) => Promise<void>
}

/** A file input's choice (webkitdirectory gives each file's path in the folder). */
export function fromInput(list: ArrayLike<File>): Source {
  const picked = Array.from(list).map((f) => ({ file: f, rel: (f as File & { webkitRelativePath?: string }).webkitRelativePath || f.name }))
  const tops = new Map<string, boolean>()
  for (const p of picked) {
    const [top, ...rest] = p.rel.split('/')
    tops.set(top, tops.get(top) || rest.length > 0)
  }
  return {
    tops: [...tops].map(([name, dir]) => ({ name, dir })),
    walk: async (take) => {
      for (let i = 0; i < picked.length; i += SLICE) take(picked.slice(i, i + SLICE), [])
    },
  }
}

/** Files the page already has (Home's first steps, a test). */
export function fromFiles(files: File[]): Source {
  return { tops: files.map((f) => ({ name: f.name, dir: false })), walk: async (take) => take(files.map((f) => ({ file: f, rel: f.name })), []) }
}

/** A drop, captured in its handler (dropcapture.ts): files at once,
 * folders walked a directory at a time, empty ones handed over as
 * folders to make. */
export function fromDrop(captured: Captured[]): Source {
  const tops = captured.flatMap((c) => {
    if (c.entry?.isDirectory) return [{ name: c.entry.name, dir: true }]
    const f = c.file
    return f ? [{ name: f.name, dir: false }] : c.entry ? [{ name: c.entry.name, dir: false }] : []
  })
  return {
    tops,
    walk: async (take, signal) => {
      const loose: Picked[] = []
      for (const c of captured) {
        if (c.entry?.isDirectory) continue
        if (c.file) loose.push({ file: c.file, rel: c.file.name })
        else if (c.entry) {
          const file = await fileOf(c.entry as FileSystemFileEntry)
          if (file) loose.push({ file, rel: c.entry.name })
          else take([], [], 1)
        }
      }
      if (loose.length) take(loose, [])
      for (const c of captured) {
        if (c.entry?.isDirectory) await walkDir(c.entry as FileSystemDirectoryEntry, c.entry.name, take, signal)
      }
    },
  }
}

/** A folder picked with the File System Access API (pickDirectory). */
export function fromHandle(h: DirHandle): Source {
  return { tops: [{ name: h.name, dir: true }], walk: (take, signal) => walkHandle(h, h.name, take, signal) }
}

// walkHandle is walkDir for a folder handle.
async function walkHandle(dir: DirHandle, rel: string, take: Take, signal: AbortSignal) {
  take([], [rel])
  const subs: DirHandle[] = []
  let files: Picked[] = []
  try {
    for await (const e of dir.values()) {
      if (signal.aborted) return
      if (e.kind === 'directory') { subs.push(e); continue }
      const file = await e.getFile().catch(() => null)
      if (!file) { take([], [], 1); continue }
      files.push({ file, rel: rel + '/' + e.name })
      if (files.length >= SLICE) { take(files, []); files = [] }
    }
  } catch {
    take([], [], 1)
  }
  if (files.length) take(files, [])
  for (const s of subs) await walkHandle(s, rel + '/' + s.name, take, signal)
}

// fileOf is a dropped entry's file; null when it cannot be read.
const fileOf = (e: FileSystemFileEntry) => new Promise<File | null>((res) => e.file(res, () => res(null)))

// walkDir reads one folder (readEntries answers in batches until it
// answers none), hands over its files in slices and the folder itself
// (so an empty one is made too), then its sub-folders, one at a time.
async function walkDir(dir: FileSystemDirectoryEntry, rel: string, take: Take, signal: AbortSignal) {
  if (signal.aborted) return
  const reader = dir.createReader()
  const subs: FileSystemDirectoryEntry[] = []
  let files: Picked[] = []
  take([], [rel])
  for (;;) {
    const batch = await new Promise<FileSystemEntry[]>((res) => reader.readEntries(res, () => { take([], [], 1); res([]) }))
    if (!batch.length || signal.aborted) break
    for (const e of batch) {
      if (e.isDirectory) subs.push(e as FileSystemDirectoryEntry)
      else {
        const file = await fileOf(e as FileSystemFileEntry)
        if (!file) { take([], [], 1); continue }
        files.push({ file, rel: rel + '/' + e.name })
        if (files.length >= SLICE) { take(files, []); files = [] }
      }
    }
  }
  if (files.length) take(files, [])
  for (const s of subs) await walkDir(s, rel + '/' + s.name, take, signal)
}

// -------------------------------------------------------------- planner --

/** What to do about names already in the folder. */
export type Resolution = 'keep' | 'replace' | 'skip'

/**
 * useUploader is the whole of an upload for a screen: the queue, the
 * question about names already there, and send(source, into, here).
 * here is the folder's items when the screen has them (the folder Files
 * shows), so nothing is asked of the server; otherwise the folder is
 * listed once.
 */
export function useUploader(onDone: () => void) {
  const uploads = useUploads(onDone)
  const [conflict, setConflict] = useState<{ names: string[]; folders: boolean; resolve: (r: Resolution | null) => void } | null>(null)

  const send = useCallback(async function start(src: Source, into: string, listed?: Item[] | null): Promise<void> {
    if (!src.tops.length) return
    let here: Item[]
    try {
      here = listed ?? (await filesApi.list(into)).children ?? []
    } catch (e) {
      const why = e instanceof ApiError ? e.message : 'Hearth could not be reached'
      return toast(`Nothing was uploaded: ${why}`, { label: 'Try again', run: () => void start(src, into) })
    }
    const existing = new Map(here.map((i) => [i.name.toLowerCase(), i]))
    const clash = src.tops.filter((t) => existing.has(t.name.toLowerCase()))
    let answer: Resolution = 'keep'
    if (clash.length) {
      const r = await new Promise<Resolution | null>((resolve) => setConflict({
        names: clash.map((c) => c.name), folders: clash.some((c) => c.dir && existing.get(c.name.toLowerCase())?.isDir), resolve,
      }))
      setConflict(null)
      if (!r) return
      answer = r
    }
    // Keep both: a clashing top gets a free name ("Photos (2)").
    const rename = new Map<string, string>()
    const skip = new Set<string>()
    const taken = here.map((i) => i.name)
    for (const c of clash) {
      const k = c.name.toLowerCase()
      if (answer === 'skip') skip.add(k)
      // Replace onto a folder is a merge; a file onto a folder (or the
      // other way) cannot replace and keeps both.
      else if (answer === 'keep' || c.dir !== !!existing.get(k)?.isDir) {
        const n = uniqueName(c.name, taken)
        taken.push(n)
        rename.set(k, n)
      }
    }
    const place = (rel: string) => {
      const parts = rel.split('/')
      const top = parts[0].toLowerCase()
      if (skip.has(top)) return null
      if (rename.has(top)) parts[0] = rename.get(top)!
      return parts
    }
    const folder = src.tops.some((t) => t.dir)
    const batch = folder || src.tops.length > LOOSE
      ? uploads.startBatch(src.tops.length === 1 ? (rename.get(src.tops[0].name.toLowerCase()) ?? src.tops[0].name) : `${src.tops.length} items`)
      : null
    if (!batch) uploads.tidy()
    const signal = batch?.ctl.signal ?? new AbortController().signal
    const dirs: Promise<void>[] = []
    const lost = (n: number) => {
      if (batch) batch.unread += n
      else if (n) toast('A file could not be read')
    }
    try {
      await src.walk((files, folders, unread = 0) => {
        if (signal.aborted) return
        lost(unread)
        for (const d of folders) {
          const parts = place(d)
          if (parts) dirs.push(uploads.ensureDir(parts.reduce((p, n) => join(p, n), into)).catch(() => lost(1)))
        }
        const jobs = []
        for (const f of files) {
          const parts = place(f.rel)
          if (!parts) continue
          const name = parts.pop()!
          jobs.push({ file: f.file, dir: parts.reduce((d, p) => join(d, p), into), name, overwrite: answer === 'replace' })
        }
        if (jobs.length) uploads.add(jobs, batch?.id)
      }, signal)
      await Promise.all(dirs)
    } finally {
      if (batch) uploads.endWalk(batch)
      onDone()
    }
  }, [uploads, onDone])

  // The question, and the panel (a screen with archive jobs draws the
  // panel itself, with them: panel(archives)).
  const dialog = <ConflictDialog names={conflict?.names ?? null} folders={!!conflict?.folders} onAnswer={(r) => conflict?.resolve(r)} />
  const panel = (archives?: ArchiveJob[]) => <UploadPanel {...uploads} archives={archives} />
  const elements = <>{dialog}{panel()}</>
  return { send, elements, dialog, panel, uploads }
}

export type Uploader = ReturnType<typeof useUploader>

/** The question about names already there, asked once for the whole upload. */
export function ConflictDialog({ names, folders, onAnswer }: { names: string[] | null; folders: boolean; onAnswer: (r: Resolution | null) => void }) {
  return (
    <Dialog open={names !== null} title={names && names.length === 1 ? `${names[0]} already exists` : `${names?.length ?? 0} names already exist`} onClose={() => onAnswer(null)}>
      {names && names.length > 1 && <ul className="muted uconflict">{names.slice(0, 6).map((n) => <li key={n}>{n}</li>)}{names.length > 6 && <li>…</li>}</ul>}
      <div className="actions">
        <Button onClick={() => onAnswer('skip')}>Skip</Button>
        <Button onClick={() => onAnswer('replace')}>{folders ? 'Merge' : 'Replace'}</Button>
        <Button kind="primary" onClick={() => onAnswer('keep')} autoFocus>Keep both</Button>
      </div>
    </Dialog>
  )
}

// ---------------------------------------------------------------- panel --

type Row = { kind: 'job'; job: Job } | { kind: 'batch'; batch: Batch; files: number; done: number; failed: number; sent: number; bytes: number; live: boolean }

// UploadPanel is the transfers panel: this tab's uploads (a row per loose
// file, one per batch), the downloads from links the server is doing
// (links.ts) and the archives being made or extracted (archives/jobs.ts),
// each with its progress and Cancel.
export function UploadPanel({ version, jobs, batches, cancel, cancelBatch, retry, retryBatch, clear, archives = [] }: Uploads & { archives?: ArchiveJob[] }) {
  const links = useLinkUploads()
  // The download whose Stop was pressed, asked about first (StopQuestion).
  const [stopping, setStopping] = useState<LinkUpload | null>(null)
  const rows = useMemo(() => {
    const out: Row[] = []
    const agg = new Map<number, Extract<Row, { kind: 'batch' }>>()
    for (const b of batches.current.values()) {
      const r = { kind: 'batch' as const, batch: b, files: b.unread, done: 0, failed: b.unread, sent: 0, bytes: 0, live: b.walking }
      agg.set(b.id, r)
      out.push(r)
    }
    for (const j of jobs.current.values()) {
      if (j.batch === undefined) { out.push({ kind: 'job', job: j }); continue }
      const r = agg.get(j.batch)
      if (!r) continue
      r.files++
      r.bytes += j.file.size
      r.sent += j.state === 'done' ? j.file.size : j.sent
      if (j.state === 'done') r.done++
      if (j.state === 'failed') r.failed++
      if (active(j)) r.live = true
    }
    return out
    // version is what changes: the refs are mutated in place.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [version])
  if (rows.length === 0 && links.length === 0 && archives.length === 0) return null
  const going = rows.filter((r) => (r.kind === 'job' ? active(r.job) : r.live)).length + links.filter(linkActive).length
  const working = archives.filter(archiveActive)
  const title = going ? `Uploading ${going}`
    : working.length ? (working.every((a) => a.kind === 'compress') ? 'Compressing' : working.every((a) => a.kind === 'extract') ? 'Extracting' : 'Archives')
      : rows.length || links.length ? 'Uploads' : 'Archives'
  return (
    <section className="uploads" aria-label="Transfers">
      <header>
        <strong>{title}</strong>
        {!going && !working.length && <IconButton icon="x" label="Close" onClick={() => { clear(); clearLinks(); forgetArchives() }} />}
      </header>
      <ul>
        {links.map((u) => (
          <li key={`link-${u.id}`} className={u.state}>
            <span className="uname" title={u.url}>{linkName(u)}</span>
            <span className="muted ustate">
              {u.state === 'done' ? <Icon name="check" size={16} /> : stateWords(u)}
              {(u.state === 'queued' || u.state === 'running') && <IconButton icon="x" label={`Stop download ${linkName(u)}`} onClick={() => setStopping(u)} />}
            </span>
            <Bar u={u} className="ubar" />
          </li>
        ))}
        {rows.map((r) => r.kind === 'job' ? <JobRow key={r.job.key} j={r.job} cancel={cancel} retry={retry} /> : (
          <li key={`b${r.batch.id}`} className={r.live ? 'sending' : r.failed ? 'failed' : r.done === r.files ? 'done' : 'cancelled'} aria-label={r.batch.name}>
            <span className="uname" title={r.batch.name}><Icon name="folder" size={16} /> {r.batch.name}</span>
            <span className="muted ustate ucount">
              {r.live
                ? `${r.done.toLocaleString()} of ${r.files.toLocaleString()}${r.batch.walking ? '+' : ''} · ${size(r.sent)} of ${size(r.bytes)}`
                : r.failed ? `${r.failed.toLocaleString()} not uploaded` : r.done === r.files ? <><Icon name="check" size={16} />{r.files.toLocaleString()} files</> : 'Cancelled'}
              {r.live && <IconButton icon="x" label={`Cancel ${r.batch.name}`} onClick={() => cancelBatch(r.batch)} />}
              {!r.live && r.files - r.done > r.batch.unread && <IconButton icon="restore" label={`Retry ${r.batch.name}`} onClick={() => retryBatch(r.batch)} />}
            </span>
            <span className="ubar"><span style={{ width: `${r.bytes ? Math.round((r.sent / r.bytes) * 100) : r.live ? 0 : 100}%` }} /></span>
          </li>
        ))}
        {archives.map((a) => <ArchiveRow key={'a' + a.id} job={a} />)}
      </ul>
      <StopQuestion u={stopping} onClose={() => setStopping(null)} />
    </section>
  )
}

// ArchiveRow is one archive job: its name, how far, and Cancel.
function ArchiveRow({ job: a }: { job: ArchiveJob }) {
  // A zip made is named as it landed ("Docs (2).zip" when Docs.zip was taken).
  const name = a.kind === 'compress' && a.result ? a.result.slice(a.result.lastIndexOf('/') + 1) : a.name
  const pct = a.state === 'done' ? 100 : a.total ? Math.min(100, Math.round((a.done / a.total) * 100)) : 0
  const cls = a.state === 'done' ? 'done' : a.state === 'failed' ? 'failed' : a.state === 'cancelled' ? 'cancelled' : 'sending'
  return (
    <li className={cls} data-archive={a.id}>
      <span className="uname" title={name}><Icon name={a.kind === 'compress' ? 'archive' : 'unarchive'} size={16} label={a.kind === 'compress' ? 'Compress' : 'Extract'} /> {name}</span>
      <span className="muted ustate">
        {a.state === 'done' ? <Icon name="check" size={16} /> : a.state === 'failed' ? a.error : a.state === 'cancelled' ? 'Cancelled'
          : a.state === 'cancelling' ? 'Cancelling' : a.state === 'queued' ? 'Waiting' : `${pct}%`}
        {(a.state === 'queued' || a.state === 'running') && (
          <IconButton icon="x" label={`Cancel ${name}`} onClick={() => void archivesApi.cancel(a.id).catch(() => {})} />
        )}
      </span>
      <span className="ubar"><span style={{ width: `${pct}%` }} /></span>
    </li>
  )
}

function JobRow({ j, cancel, retry }: { j: Job; cancel: (j: Job) => void; retry: (j: Job) => void }) {
  return (
    <li className={j.state}>
      <span className="uname" title={j.dest}>{j.file.name}</span>
      <span className="muted ustate">
        {j.state === 'done' ? <Icon name="check" size={16} /> : j.state === 'failed' ? j.error : j.state === 'cancelled' ? 'Cancelled'
          : `${size(j.sent)} / ${size(j.file.size)}`}
        {active(j) && <IconButton icon="x" label={`Cancel ${j.file.name}`} onClick={() => cancel(j)} />}
        {j.state === 'failed' && <IconButton icon="restore" label={`Retry ${j.file.name}`} onClick={() => retry(j)} />}
      </span>
      <span className="ubar"><span style={{ width: `${j.file.size ? Math.round((j.sent / j.file.size) * 100) : 100}%` }} /></span>
    </li>
  )
}
