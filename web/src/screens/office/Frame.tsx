// OfficeFrame is the office engine's editor in a frame on the engine's own
// origin (so it can read nothing of Hearth's). It posts the open request
// (the access token and the engine's settings) into the frame as a form,
// so the token never appears in an address, and turns the editor's WOPI
// messages into a few events for the page around it: Hearth Office's page
// says Frame_Ready and Document_Loaded, and reports a document it could
// not open as Action_Load_Resp with success false. Host_PostmessageReady
// answers Frame_Ready, as WOPI's host does.
//
// With standby (an editor kept ready, standby.ts), the engine's frame is
// the one kept ready at the end of the page: it is placed over the stage,
// given the open request, and its messages are taken as its own frame's
// would be. If that frame cannot open the document (it says "failed"),
// the document opens in a frame of its own as without it.
import { lazy, Suspense, useEffect, useId, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { Button, Loading } from '../../ui/ui'
import type { OfficeSession } from './api'
import type { Claimed } from './standby'
import { officeExit, type ExitState } from './closing'
import type { Asked } from './FromHearth'

const FromEditor = lazy(() => import('./FromEditor').then((m) => ({ default: m.FromEditor })))
const FromHearth = lazy(() => import('./FromHearth').then((m) => ({ default: m.FromHearth })))

export type FrameEvents = {
  // The editor's own close button.
  onClose: () => void
  // Its Share and Version history entries open Hearth's own panels.
  onShare?: () => void
  onVersions?: () => void
  // It renamed the file.
  onRename?: (name: string) => void
  // It could not open the document (damaged, or not what its name says).
  onLoadFailed?: () => void
}

// LOAD_LIMIT: an editor that has not said it is ready by then is shown
// with a message (the engine may be down); it may still come.
const LOAD_LIMIT = 30000

// addins: answer the editor's add-ins (References, AI Tools, Spelling
// and grammar, Speech input) for a signed-in person (bridge.ts), its
// requests for a picture or a file from Hearth, and what it asks about
// people and copies (FromEditor.tsx); a link's visitor has none.
export function OfficeFrame({ session, addins, standby, onClose, onShare, onVersions, onRename, onLoadFailed }:
  { session: OfficeSession; addins?: boolean; standby?: Claimed | null } & FrameEvents) {
  const name = 'office-' + useId().replace(/[^a-z0-9]/gi, '')
  const own = useRef<HTMLIFrameElement>(null)
  const stage = useRef<HTMLDivElement>(null)
  const layer = useRef<HTMLDivElement>(null)
  // kept: the frame kept ready is the editor (until it says it failed).
  const [kept, setKept] = useState(!!standby)
  // The editor's window, whichever frame holds it.
  const editor = () => (kept && standby ? standby.frame : own.current)?.contentWindow
  const post = (id: string, values: Record<string, unknown> = {}) =>
    editor()?.postMessage(JSON.stringify({ MessageId: id, SendTime: Date.now(), Values: values }), session.engineOrigin)
  const [loadedIn, setLoadedIn] = useState<number | null>(null)
  const [slow, setSlow] = useState(false)
  const [failed, setFailed] = useState(false)
  const [leaving, setLeaving] = useState<ExitState>(null)
  // What the editor asked for from the person's Files, while they pick.
  const [asked, setAsked] = useState<Asked | null>(null)
  const closing = useRef<ReturnType<typeof officeExit> | null>(null)
  // The latest handlers, read by the one message listener.
  const handlers = useRef({ onClose, onShare, onVersions, onRename, onLoadFailed })
  handlers.current = { onClose, onShare, onVersions, onRename, onLoadFailed }

  useEffect(() => {
    setLoadedIn(null)
    setSlow(false)
    setFailed(false)
    const started = performance.now()
    setLeaving(null)
    setAsked(null)
    const exit = officeExit(() => kept && standby ? standby.frame : own.current, session.engineOrigin, setLeaving)
    closing.current = exit
    const onMessage = (e: MessageEvent) => {
      if (e.origin !== session.engineOrigin || e.source !== editor() || typeof e.data !== 'string') return
      let m: { MessageId?: string; Values?: Record<string, unknown>; hearthStandby?: string }
      try {
        m = JSON.parse(e.data)
      } catch {
        return
      }
      if (m.hearthStandby === 'failed' && kept) {
        setKept(false)
        return
      }
      const h = handlers.current
      switch (m.MessageId) {
        case 'App_LoadingStatus':
          if (m.Values?.Status === 'Frame_Ready') post('Host_PostmessageReady')
          if (m.Values?.Status === 'Document_Loaded') {
            if (session.mode === 'edit' && m.Values.HearthPrepareClose === true) exit.enable()
            const ms = Math.round(performance.now() - started)
            setLoadedIn(ms)
            performance.mark('hearth-office-loaded')
          }
          break
        case 'Hearth_CloseReady':
          exit.reply(m.Values?.Request, m.Values?.Ready)
          break
        case 'Action_Load_Resp':
          // A document the engine could not read (damaged, or not what
          // its name says); a lost connection is not reported so.
          if (m.Values?.success === false) {
            setFailed(true)
            h.onLoadFailed?.()
          }
          break
        case 'UI_Close':
          h.onClose()
          break
        case 'UI_Sharing':
        case 'UI_Share':
          h.onShare?.()
          break
        case 'UI_FileVersions':
          h.onVersions?.()
          break
        // Its picture menus' entry for Hearth. An engine that takes
        // several pictures at once says so.
        case 'UI_InsertGraphic':
          if (addins) setAsked({ what: 'picture', multiple: m.Values?.Multiple as boolean | undefined })
          break
        case 'Hearth_RequestFileLink':
          if (addins) setAsked({ what: 'link' })
          break
        // The list of a mail merge, or a document to compare with.
        case 'Hearth_RequestFile':
          if (addins) setAsked({ what: 'file', kind: m.Values?.Kind === 'spreadsheet' ? 'spreadsheet' : 'document', use: String(m.Values?.For) })
          break
        case 'File_Rename':
          if (typeof m.Values?.NewName === 'string') h.onRename?.(m.Values.NewName)
          break
      }
    }
    addEventListener('message', onMessage)
    const t = setTimeout(() => setSlow(true), LOAD_LIMIT)
    const stop = () => {
      closing.current = null
      exit.stop()
      clearTimeout(t)
      removeEventListener('message', onMessage)
    }
    if (kept && standby) {
      standby.open()
      return stop
    }
    // The open request: a form posted into the frame (built from DOM
    // nodes; no markup from strings).
    const form = document.createElement('form')
    form.method = 'post'
    form.action = session.action
    form.target = name
    form.hidden = true
    for (const [k, v] of Object.entries(session.fields)) {
      const input = document.createElement('input')
      input.type = 'hidden'
      input.name = k
      input.value = v
      form.appendChild(input)
    }
    document.body.appendChild(form)
    form.submit()
    form.remove()
    return stop
    // editor and post read kept and standby, which are in the list; addins
    // never changes while a document is open.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [session, name, kept, standby])

  // The frame kept ready, placed over the stage and kept there as the
  // stage moves or changes size; removed with the screen, or when it
  // failed and the document opened in a frame of its own.
  useEffect(() => {
    if (!standby) return
    if (!kept) {
      standby.release()
      return
    }
    const f = standby.frame
    const place = () => {
      const r = stage.current?.getBoundingClientRect()
      if (!r) return
      const box = { left: r.left + 'px', top: r.top + 'px', width: r.width + 'px' }
      if (layer.current) Object.assign(layer.current.style, box)
      Object.assign(f.style, box, { height: r.height + 'px',
        visibility: 'visible', pointerEvents: 'auto', zIndex: '1' })
    }
    place()
    // The class of the screen's own frame (its background; tests find
    // the editor by it).
    f.classList.add('office-frame')
    f.removeAttribute('aria-hidden')
    f.tabIndex = 0
    f.title = session.name
    const ro = new ResizeObserver(place)
    if (stage.current) ro.observe(stage.current)
    addEventListener('resize', place)
    return () => {
      ro.disconnect()
      removeEventListener('resize', place)
      standby.release()
    }
  }, [standby, kept, session.name])

  // The add-ins' requests: the bridge (small) loads with the editor; each
  // add-in's handler, and the citation engine, only when first asked.
  useEffect(() => {
    if (!addins) return
    let stop = () => {}
    let live = true
    void import('./bridge').then((b) => {
      if (live) stop = b.listen(editor, session.engineOrigin, session.fileId)
    })
    return () => { live = false; stop() }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [addins, session, kept, standby])

  const notice = leaving && (
    <div className="office-exit" role={leaving === 'waiting' ? 'status' : 'alert'}>
      <span>{leaving === 'waiting' ? 'Saving changes…' : 'The editor could not confirm the save. Check your connection and try again, or leave without the last changes.'}</span>
      <Button onClick={() => closing.current?.cancel()}>Keep editing</Button>
      {leaving === 'failed' && <Button kind="danger" onClick={() => closing.current?.leave()}>Leave without saving</Button>}
    </div>
  )
  return (
    <div ref={stage} className="office-stage" data-loaded-ms={loadedIn ?? undefined} data-standby={kept ? '' : undefined}>
      {/* On a phone the whole Office screen sits below the kept frame.
          Put its notice beside the frame without moving the editor. */}
      {kept && standby ? createPortal(<div ref={layer} className="office-exit-layer">{notice}</div>, document.body) : notice}
      {loadedIn === null && !failed && (
        <div className="office-loading" aria-live="polite">
          <Loading />
          {slow && <p className="muted">The editor is taking long to answer. <Button onClick={() => location.reload()}>Try again</Button></p>}
        </div>
      )}
      {/* The engine's origin is named in the allow list: this frame has no
          src (the form posts into it), and a feature listed bare is then
          given to Hearth's own origin only, so Chromium refused the
          editor's clipboard read ("blocked because of a permissions
          policy") and the menu's Paste fell back to the keyboard dialog. */}
      {!kept && <iframe ref={own} name={name} title={session.name} className="office-frame"
        allow={['clipboard-read', 'clipboard-write', 'microphone', 'fullscreen'].map((f) => `${f} ${session.engineOrigin}`).join('; ')} allowFullScreen />}
      {addins && <Suspense fallback={null}><FromEditor editor={editor} post={post} session={session} onShare={onShare} /></Suspense>}
      {asked && (
        <Suspense fallback={null}>
          <FromHearth asked={asked} answer={post} onClose={() => {
            setAsked(null)
            // The keyboard goes back to the document. An engine that does not
            // say whether it takes several fails on this in spreadsheets.
            if (asked.what !== 'picture' || asked.multiple !== undefined) post('Grab_Focus')
          }} />
        </Suspense>
      )}
    </div>
  )
}
