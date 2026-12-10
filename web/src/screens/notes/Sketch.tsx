// The sketch editor: Excalidraw (MIT) over the page, for a sketch block.
// A sketch is one file, <notebook>/_resources/<id>.excalidraw.png: a
// picture any viewer shows, with the editable scene inside it (Excalidraw
// embeds it in the PNG), so there is nothing else to keep in step. It
// saves a moment after each change and on closing. While it is open,
// another person's save of the same sketch is merged in (Excalidraw's own
// reconciliation, element by element), so two people can draw at once.
//
// Excalidraw's fonts are served from Hearth (/assets/excalidraw/, copied
// at build); its library panel stays hidden (it draws its items through
// innerHTML, which the page's Trusted Types policy refuses).

// Built-ins newer than the browser targets, before Excalidraw loads
// (lib/compat: its Mermaid import calls URL.canParse).
import '../../lib/compat'
import { useCallback, useEffect, useRef, useState } from 'react'
import { Excalidraw, exportToBlob, loadFromBlob, newElementWith, reconcileElements, CaptureUpdateAction } from '@excalidraw/excalidraw'
import '@excalidraw/excalidraw/index.css'
import { api } from '../../api/client'
import { isDark } from '../../lib/dark'
import { on } from '../../lib/events'
import { Button, toast } from '../../ui/ui'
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
type Elements = ReturnType<API['getSceneElementsIncludingDeleted']>

const base = (p: string) => p.split('/').pop() ?? p
const fileURL = (p: string) => '/api/v1/files/content?path=' + encodeURIComponent(p)

async function sceneOf(path: string) {
  const res = await fetch(fileURL(path), { credentials: 'same-origin', cache: 'no-store' })
  if (!res.ok) throw new Error('The sketch could not be read')
  return loadFromBlob(await res.blob(), null, null)
}

// fingerprint changes whenever any element does.
const fingerprint = (els: Elements) => els.map((e) => `${e.id}:${e.version}`).join(',')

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
  const saved = useRef('')
  const saving = useRef<Promise<void> | null>(null)
  const ownSave = useRef(0)
  const timer = useRef<ReturnType<typeof setTimeout> | null>(null)
  const dark = isDark()
  const [initial] = useState(() => start ? sceneOf(start).then((s) => {
    saved.current = fingerprint(s.elements as Elements)
    return { elements: s.elements, appState: { ...s.appState, viewBackgroundColor: '#ffffff' }, files: s.files, scrollToContent: true }
  }) : Promise.resolve({ elements: [], appState: { viewBackgroundColor: '#ffffff' } }))

  const save = useCallback(async () => {
    const x = apiRef.current
    if (!x) return
    const fp = fingerprint(x.getSceneElementsIncludingDeleted())
    if (fp === saved.current) return
    const blob = await whiteboardPng(x)
    ownSave.current = Date.now()
    if (!pathRef.current) {
      if (!create) return
      const p = await create(blob)
      pathRef.current = p
      setPath(p)
    } else {
      await api('PUT', '/files/content?path=' + encodeURIComponent(pathRef.current) + '&overwrite=true', undefined, { raw: blob, type: 'image/png' })
    }
    saved.current = fp
  }, [create])

  const queue = useCallback(() => {
    if (timer.current) clearTimeout(timer.current)
    timer.current = setTimeout(() => {
      saving.current = (saving.current ?? Promise.resolve()).then(save).catch(() => toast('The sketch could not be saved'))
    }, 1200)
  }, [save])

  // Another save of this sketch (not ours): merge its elements in.
  useEffect(() => {
    if (!path) return
    return on('files', (d: { name?: string }) => {
      if (d.name !== base(path) || Date.now() - ownSave.current < 2500) return
      void sceneOf(path).then((s) => {
        const x = apiRef.current
        if (!x) return
        const merged = reconcileElements(x.getSceneElementsIncludingDeleted(), s.elements as unknown as Parameters<typeof reconcileElements>[1], x.getAppState())
        x.updateScene({ elements: merged, captureUpdate: CaptureUpdateAction.NEVER })
        saved.current = fingerprint(x.getSceneElementsIncludingDeleted())
      }, () => {})
    })
  }, [path])

  const close = async () => {
    if (timer.current) clearTimeout(timer.current)
    try {
      await saving.current
      await save()
    } catch {
      toast('The sketch could not be saved')
    }
    onClose()
  }
  useEffect(() => () => { if (timer.current) clearTimeout(timer.current) }, [])

  return (
    <div className="sketch-overlay" role="dialog" aria-modal="true" aria-label="Sketch">
      <div className="sketch-bar">
        <strong className="sketch-title">{title ? title.replace(/\.excalidraw\.png$/i, '') : 'Sketch'}</strong>
        <span className="grow" />
        <Button kind="primary" onClick={() => void close()}>Done</Button>
      </div>
      <div className="sketch-canvas">
        <Excalidraw initialData={initial} excalidrawAPI={(x) => { apiRef.current = x }} theme={dark ? 'dark' : 'light'}
          onChange={(els) => { if (fingerprint(els as Elements) !== saved.current) queue() }}
          UIOptions={{ canvasActions: { loadScene: false, saveToActiveFile: false, export: false, saveAsImage: false, toggleTheme: false } }} />
      </div>
    </div>
  )
}
