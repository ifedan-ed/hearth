// The call's whiteboard on screen (docs/decisions.md, "A whiteboard in a
// call"): Excalidraw, the drawing engine of Hearth's whiteboard documents
// (notes' Sketch.tsx, Talk's + New whiteboard), on the board everyone in
// this room of the call shares (board.ts). What is drawn here goes to the
// room as it changes; what comes from the others is merged in by
// Excalidraw's own reconciliation and never enters this person's Undo,
// which takes back their own strokes only. Pen, shapes, text and the
// eraser are Excalidraw's; Clear is a host's (every element deleted), and
// Excalidraw's own Reset the canvas is hidden from everyone. While a host
// keeps the drawing to the hosts, everyone else looks on.
//
// Save keeps the board as a whiteboard document, the same file Talk's +
// New whiteboard makes (<name>.excalidraw.png: a picture with the
// drawing inside, opened again by any whiteboard): in a chat's call in
// the chat's folder in Files (Talk/<chat>), shared with the members to
// edit and put in the chat as a card, then saved over on each Save; in a
// meeting's call (which has no chat) it is downloaded.
//
// The engine comes from notes' sketch chunk (Sketch.tsx re-exports it),
// so the call carries no second copy of Excalidraw; the board's state is
// handed in by Extras.tsx, whose chunk holds it.
import { useCallback, useEffect, useRef, useState, useSyncExternalStore } from 'react'
import { api } from '../../../api/client'
import { isDark } from '../../../lib/dark'
import { IconButton, toast } from '../../../ui/ui'
import { CaptureUpdateAction, Excalidraw, newElementWith, reconcileElements, whiteboardPng, type API } from '../../notes/Sketch'
import type * as Model from './board'
import * as bo from './breakouts'
import * as live from './live'
import { act } from './people'

type Remote = Parameters<typeof reconcileElements>[1]
type Initial = NonNullable<React.ComponentProps<typeof Excalidraw>['initialData']>

// SEND_EVERY: how often a drawing in progress goes to the room (a stroke
// shows on the others' screens as it is drawn, not only at its end).
const SEND_EVERY = 60

export default function Board({ board, full, host, onView }: {
  board: typeof Model; full: boolean; host: boolean; onView: (v: 'off' | 'side' | 'full') => void
}) {
  const apiRef = useRef<API | null>(null)
  const timer = useRef<ReturnType<typeof setTimeout> | null>(null)
  const [initial] = useState(() => ({ elements: [...board.getBoard().els.values()], appState: { viewBackgroundColor: '#ffffff' }, scrollToContent: true }) as unknown as Initial)
  // saved: the board's file once saved (each later Save goes over it).
  const saved = useRef('')
  const [saving, setSaving] = useState(false)
  // all: everyone may draw; without hosts there is nobody to change it.
  const { plan } = useSyncExternalStore(bo.subscribe, bo.getBreakouts)
  const all = plan?.board !== false

  // The others' changes: merged into the drawing as they come.
  useEffect(() => board.subscribe((remote) => {
    const x = apiRef.current
    if (!x || !remote.length) return
    const merged = reconcileElements(x.getSceneElementsIncludingDeleted(), remote as unknown as Remote, x.getAppState())
    x.updateScene({ elements: merged, captureUpdate: CaptureUpdateAction.NEVER })
  }), [board])
  useEffect(() => () => { if (timer.current) clearTimeout(timer.current) }, [])

  // This person's changes: to the room, at most every SEND_EVERY ms.
  const changed = useCallback(() => {
    if (timer.current) return
    timer.current = setTimeout(() => {
      timer.current = null
      const x = apiRef.current
      if (x) void board.draw(x.getSceneElementsIncludingDeleted() as unknown as Model.El[])
    }, SEND_EVERY)
  }, [board])

  // clear: a host deletes everything, for everyone (a step of their own
  // Undo, like any change of theirs).
  const clear = () => {
    const x = apiRef.current
    if (!x) return
    x.updateScene({ elements: x.getSceneElementsIncludingDeleted().map((e) => (e.isDeleted ? e : newElementWith(e, { isDeleted: true }))), captureUpdate: CaptureUpdateAction.IMMEDIATELY })
    changed()
  }

  const save = async () => {
    const x = apiRef.current
    if (!x || saving) return
    setSaving(true)
    try {
      const png = await whiteboardPng(x)
      const l = live.getLive()
      const name = `Whiteboard ${new Date().toISOString().slice(0, 16).replace('T', ' ').replace(':', '.')}.excalidraw.png`
      if (!l?.room) {
        const a = document.createElement('a')
        a.href = URL.createObjectURL(png)
        a.download = name
        a.click()
        setTimeout(() => URL.revokeObjectURL(a.href), 1000)
      } else if (saved.current) {
        await api('PUT', '/files/content?path=' + encodeURIComponent(saved.current) + '&overwrite=true', undefined, { raw: png, type: 'image/png' })
        toast('Whiteboard saved')
      } else {
        // The chat's folder and its card: Talk's own (attach.ts), in memory
        // already in a chat's call.
        const t = await import('../attach')
        const item = await t.uploadToTalkFolder(l.room, new File([png], name, { type: 'image/png' }))
        await t.shareIntoChat(l.room, item, 0, t.CAN_EDIT)
        saved.current = item.path
        toast('Whiteboard saved to the chat')
      }
    } catch {
      toast('The whiteboard could not be saved')
    } finally {
      setSaving(false)
    }
  }

  return (
    <>
      <div className="call-board-bar">
        <strong className="call-board-title">Whiteboard</strong>
        <span className="grow" />
        {!all && <span className="call-board-note">Only hosts draw</span>}
        {plan?.host && <IconButton icon={all ? 'lockOpen' : 'lock'} label={all ? 'Let only hosts draw' : 'Let everyone draw'} onClick={() => void act({ do: 'board', on: !all }).catch(() => toast('That could not be changed'))} />}
        {host && <IconButton icon="trash" label="Clear the whiteboard" onClick={clear} />}
        <IconButton icon={live.getLive()?.room ? 'save' : 'download'} label={live.getLive()?.room ? 'Save to the chat' : 'Download'} onClick={() => void save()} disabled={saving} />
        <IconButton icon={full ? 'minimize' : 'maximize'} label={full ? 'Beside the videos' : 'Full view'} onClick={() => onView(full ? 'side' : 'full')} />
        <IconButton icon="x" label="Close" onClick={() => onView('off')} />
      </div>
      <div className="call-board-canvas">
        <Excalidraw initialData={initial} excalidrawAPI={(x) => { apiRef.current = x }} theme={isDark() ? 'dark' : 'light'} onChange={changed} viewModeEnabled={!all && !plan?.host}
          UIOptions={{ canvasActions: { clearCanvas: false, loadScene: false, saveToActiveFile: false, export: false, saveAsImage: false, toggleTheme: false },
            tools: { image: false } }} />
      </div>
    </>
  )
}
