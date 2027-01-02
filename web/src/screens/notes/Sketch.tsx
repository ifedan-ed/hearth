// The sketch editor: Excalidraw (MIT) over the page, for a sketch block.
// A sketch is one file, <notebook>/_resources/<id>.excalidraw.png: a
// picture any viewer shows, with the editable scene inside it (Excalidraw
// embeds it in the PNG), so there is nothing else to keep in step. It
// saves a moment after each change and on closing. While it is open,
// another person's save of the same sketch is merged in (Excalidraw's own
// reconciliation, element by element), so two people can draw at once: a
// save replaces only the version this tab has merged (If-Match), and what
// is on screen counts as saved only when the file has it (sketchheld.ts).
//
// Excalidraw's fonts are served from Hearth (/assets/excalidraw/, copied
// at build); its library panel stays hidden (it draws its items through
// innerHTML, which the page's Trusted Types policy refuses).

// Built-ins newer than the browser targets, before Excalidraw loads
// (lib/compat: its Mermaid import calls URL.canParse).
import '../../lib/compat'
import { useCallback, useEffect, useLayoutEffect, useRef, useState } from 'react'
import { Excalidraw, exportToBlob, loadFromBlob, newElementWith, reconcileElements, CaptureUpdateAction } from '@excalidraw/excalidraw'
import '@excalidraw/excalidraw/index.css'
import { api, ApiError } from '../../api/client'
import { isDark } from '../../lib/dark'
import { on } from '../../lib/events'
import { holdPage } from '../../lib/stale'
import { ask, Button, toast } from '../../ui/ui'
import { Waiting } from '../../ui/waiting'
import { heldBy, sameHeld, takenOut, type Held } from './sketchheld'
import './sketch.css'


export type API = Parameters<NonNullable<React.ComponentProps<typeof Excalidraw>['excalidrawAPI']>>[0]

// What a call's live whiteboard draws with (talk/call/Board.tsx): the
// same engine from this chunk, so the board brings no second copy of it.
export { CaptureUpdateAction, Excalidraw, newElementWith, reconcileElements }

// whiteboardPng is a whiteboard document's file: the picture with the
// drawing inside it (a sketch's, a call board's saved to its chat).
export function whiteboardPng(x: API) {
  return exportToBlob({ elements: x.getSceneElements(), appState: { ...x.getAppState(), exportEmbedScene: true, exportBackground: true, viewBackgroundColor: '#ffffff' },
    files: x.getFiles(), mimeType: 'image/png', exportPadding: 16 })
}
const base = (p: string) => p.split('/').pop() ?? p
const fileURL = (p: string) => '/api/v1/files/content?path=' + encodeURIComponent(p)

async function sceneOf(path: string) {
  const res = await fetch(fileURL(path), { credentials: 'same-origin', cache: 'no-store' })
  if (!res.ok) throw new Error('The sketch could not be read')
  // The version, as Files' answers and events name it: without quotes, or a
  // compressing proxy's mark.
  return { ...await loadFromBlob(await res.blob(), null, null), etag: (res.headers.get('ETag') ?? '').replace(/^W\/|"/g, '') }
}

type Initial = Awaited<Exclude<React.ComponentProps<typeof Excalidraw>['initialData'], (() => unknown) | undefined>>

type Props = {
  // path: the sketch's file; absent for a new sketch, which create stores.
  path?: string
  create?: (png: Blob) => Promise<string>
  onClose: () => void
  // title: the whiteboard's name for its bar (a chat's whiteboard is a
  // file of its own); "Sketch" when absent.
  title?: string
}

export default function SketchEditor({ path: start, create, onClose, title }: Props) {
  const [path, setPath] = useState(start)
  const pathRef = useRef(start)
  const apiRef = useRef<API | null>(null)
  // The file as this tab last read or wrote it: what it holds, and its
  // version ('' until it is known).
  const held = useRef<Held>(new Map())
  const etag = useRef('')
  // Saves and merges, one after another.
  const working = useRef<Promise<void>>(Promise.resolve())
  const timer = useRef<ReturnType<typeof setTimeout> | null>(null)
  const dark = isDark()
  // The drawing to begin with. Nothing can be drawn before the file is
  // read: saved over one that could not be, it would take its place.
  const [initial, setInitial] = useState<Initial | null>(() => start ? null : { elements: [], appState: { viewBackgroundColor: '#ffffff' } })
  const [failed, setFailed] = useState<unknown>(null)
  const load = useCallback(async () => {
    if (start) await sceneOf(start).then((s) => {
      held.current = heldBy(s.elements)
      etag.current = s.etag
      setInitial({ elements: s.elements, appState: { ...s.appState, viewBackgroundColor: '#ffffff' }, files: s.files, scrollToContent: true })
    }, setFailed)
  }, [start])
  useEffect(() => void load(), [load])

  // merge brings the file's elements in as they are now.
  const merge = useCallback(async (from: string) => {
    const s = await sceneOf(from)
    const x = apiRef.current
    if (!x) return
    const mine = x.getSceneElementsIncludingDeleted()
    const out = takenOut(mine, s.elements, held.current)
    const merged = reconcileElements(mine.map((e) => out.has(e.id) ? newElementWith(e, { isDeleted: true }) : e), s.elements as unknown as Parameters<typeof reconcileElements>[1], x.getAppState())
    held.current = heldBy(s.elements)
    etag.current = s.etag
    // Its pictures first, or they would be empty frames here and be left
    // out of this tab's next save.
    x.addFiles(Object.values(s.files))
    x.updateScene({ elements: merged, captureUpdate: CaptureUpdateAction.NEVER })
  }, [])

  const save = useCallback(async () => {
    for (let attempt = 0; ; attempt++) {
      const x = apiRef.current
      if (!x) return
      const now = heldBy(x.getSceneElementsIncludingDeleted())
      if (sameHeld(now, held.current)) return
      const blob = await whiteboardPng(x)
      const at = pathRef.current
      if (!at) {
        if (!create) return
        const p = await create(blob)
        pathRef.current = p
        setPath(p)
        held.current = now
        return
      }
      try {
        // A sketch made here has no version yet: read, and merged, first.
        if (!etag.current) throw new ApiError(412, '', '')
        const r = await api<{ etag: string }>('PUT', '/files/content?path=' + encodeURIComponent(at) + '&overwrite=true', undefined, { raw: blob, type: 'image/png', headers: { 'If-Match': etag.current } })
        etag.current = r.etag
        held.current = now
        return
      } catch (e) {
        // Another person's save came first: theirs in, then both saved.
        if (!(e instanceof ApiError) || e.status !== 412 || attempt >= 3) throw e
        await merge(at)
      }
    }
  }, [create, merge])

  // next does something with the file once what is under way is done.
  const next = useCallback((work: () => Promise<void>) => {
    const done = working.current.then(work)
    working.current = done.catch(() => {})
    return done
  }, [])
  const queue = useCallback(() => {
    if (timer.current) clearTimeout(timer.current)
    timer.current = setTimeout(() => void next(save).catch(() => toast('The sketch could not be saved')), 1200)
  }, [next, save])

  // Another save of this sketch: merge its elements in. This tab's own is
  // known by its version, once its answer is there.
  useEffect(() => {
    if (!path) return
    return on('files', (d: { name?: string; etag?: string }) => {
      if (d.name !== base(path)) return
      void next(async () => {
        if (d.etag && d.etag === etag.current) return
        await merge(path)
        if (apiRef.current && !sameHeld(heldBy(apiRef.current.getSceneElementsIncludingDeleted()), held.current)) queue()
      }).catch(() => {})
    })
  }, [path, next, merge, queue])

  const close = async () => {
    if (timer.current) clearTimeout(timer.current)
    try {
      await next(save)
    } catch {
      // It stays open, so nothing drawn is lost, unless the person says so.
      if (!(await ask('The sketch could not be saved. Close it without saving?', 'Close without saving'))) return
      apiRef.current = null
    }
    onClose()
  }
  // Left by Back, or with a save that failed: what is drawn is saved from
  // a copy, as the editor goes with the page (in a layout effect, before
  // it does). Closing the tab asks.
  const dirty = () => !!apiRef.current && !sameHeld(heldBy(apiRef.current.getSceneElementsIncludingDeleted()), held.current)
  useEffect(() => holdPage(dirty, true), [])
  const leave = useRef(() => {})
  leave.current = () => {
    if (timer.current) clearTimeout(timer.current)
    const x = apiRef.current
    if (!x || !dirty()) return
    let all = x.getSceneElementsIncludingDeleted()
    const state = x.getAppState()
    const files = { ...x.getFiles() }
    apiRef.current = {
      ...x, getSceneElementsIncludingDeleted: () => all, getSceneElements: () => all.filter((e) => !e.isDeleted) as unknown as ReturnType<API['getSceneElements']>,
      getAppState: () => state, getFiles: () => files,
      addFiles: (more) => { for (const f of more) files[f.id] = f },
      updateScene: (s) => { if (s.elements) all = s.elements as unknown as typeof all },
    }
    void next(save).catch(() => toast('The sketch could not be saved'))
  }
  useLayoutEffect(() => () => leave.current(), [])

  // The keys are the sketch's, not the page's under it.
  useLayoutEffect(() => (document.activeElement as HTMLElement | null)?.blur(), [])
  return (
    <div className="sketch-overlay" role="dialog" aria-modal="true" aria-label="Sketch">
      <div className="sketch-bar">
        <strong className="sketch-title">{title ? title.replace(/\.excalidraw\.png$/i, '') : 'Sketch'}</strong>
        <span className="grow" />
        <Button kind="primary" onClick={() => void close()}>Done</Button>
      </div>
      <div className="sketch-canvas">
        {!initial && <Waiting error={failed} retry={load} />}
        {initial && <Excalidraw autoFocus initialData={initial} excalidrawAPI={(x) => { apiRef.current = x }} theme={dark ? 'dark' : 'light'}
          onChange={(els) => { if (!sameHeld(heldBy(els), held.current)) queue() }}
          UIOptions={{ canvasActions: { loadScene: false, saveToActiveFile: false, export: false, saveAsImage: false, toggleTheme: false } }} />}
      </div>
    </div>
  )
}
