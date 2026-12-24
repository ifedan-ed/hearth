// A Typst document (.typ) opened from Files: its pages, compiled in the
// browser (preview.ts, a worker), with Edit for people who may change it:
// the source in a code editor beside the live preview on a wide screen,
// behind Write and Preview tabs on a phone. Several people edit at once
// (co-editing, live.ts and Editor.tsx's LivePane): the server holds the
// text and writes the file, so there is no Save; each write is a version
// in Files. Export PDF makes
// the PDF on the server with the same compiler and fonts
// (../ExportPDF.tsx).
//
// Opened at its own address (/typst/<id>, Route.tsx) too: there `edit`
// starts in the editor (a document just made), and in a native app's web
// view (lib/inApp.ts) the app's own bar has the way back and the name, so
// this bar keeps only what the app's lacks: Edit, View, Cite and Export.
// Details and Download are the app's own there.
//
// This file and the preview load when a .typ file opens (modules/typst.ts
// registers it as a lazy opener); the editor (CodeMirror) only when Edit
// is pressed; the compiler's WebAssembly in the worker, cached by the
// browser after its first use.
import { offered } from '../../../lib/boot'
import { focusViewerClose } from '../viewerFocus'
import { lazy, Suspense, useEffect, useMemo, useRef, useState } from 'react'
import { inApp } from '../../../lib/inApp'
import { useMedia } from '../../../lib/media'
import { useBackCloses } from '../../../lib/viewport'
import type { OpenWithProps } from '../../../shell/modules'
import { IconButton, Loading } from '../../../ui/ui'
import { ExportPDF } from '../ExportPDF'
import { can, filesApi, P, urls } from '../fapi'
import { parent } from '../paths'
import { downloadText, TextReadAlert, useTextKeys, useTextRead } from '../textRead'
import type { FileSource } from './access'
import type { EditorHandle } from './Editor'
import { Preview, type Mark } from './Preview'
import { useTypstPreview } from './usePreview'
import type { Diagnostic } from './protocol'
import '../markdown/markdown.css'
import './typst.css'
import '../../../ui/shared.css'

const editorModule = () => import('./Editor')
const LivePane = lazy(() => editorModule().then((m) => ({ default: m.LivePane })))
// Citing (Cite.tsx), reached through the editor's chunk (so this screen
// carries no list of the dialog's dependencies): only when Edit or Cite
// is pressed.
const citing = () => editorModule().then((m) => m.loadCite())
const Cite = lazy(() => citing().then((m) => ({ default: m.Cite })))

// wide: the editor shows its preview beside the source.
const WIDE = '(min-width: 900px)'

// edit: start in the editor once the text has loaded (where the person
// may change it).
export function TypstFile({ item, onClose, onDetails, edit }: OpenWithProps & { edit?: boolean }) {
  const { file, editing, setEditing, error, reload } = useTextRead(item)
  useTextKeys(onClose, editing)
  useBackCloses(!inApp, onClose, true)
  const [tab, setTab] = useState<'write' | 'preview'>('write')
  const wide = useMedia(WIDE)
  const editable = can(item, P.update) && !file?.unreadable && !item.crypt
  // The person's own fonts in the folder and its "fonts" folder (the
  // server uses the same: typst.FontLister); the preview starts once
  // they are known.
  const [fonts, setFonts] = useState<string[] | null>(null)
  useEffect(() => {
    let live = true
    const isFont = (n: string) => /\.(ttf|otf|ttc|otc)$/i.test(n)
    const dir = parent(item.path)
    void Promise.all(['', 'fonts'].map((sub) => filesApi.list(sub ? `${dir.replace(/\/$/, '')}/${sub}` : dir)
      .then((r) => (r.children ?? []).filter((c) => !c.isDir && isFont(c.name)).map((c) => (sub ? `${sub}/${c.name}` : c.name)), () => [] as string[])))
      .then((ls) => { if (live) setFonts(ls.flat()) })
    return () => { live = false }
  }, [item.path])
  const source = useMemo<FileSource>(() => ({ prefix: urls.content('').replace(/path=.*$/, 'path='), folder: parent(item.path), fonts: fonts ?? [] }), [item.path, fonts])
  const { previewer, compiled } = useTypstPreview(item.name, source)
  const editor = useRef<EditorHandle | null>(null)
  const [citeOpen, setCiteOpen] = useState(false)
  // The newest text while editing (the preview shows it after View).
  const latest = useRef<string | null>(null)
  // Live editing saves by id outside the viewer. Its last saved version
  // can be newer than the one the viewer opened.
  const downloadSource = () => { if (file) downloadText(item, latest.current === null ? file.etag : undefined) }
  // The caret's line shown on its page; a click in the pages finds its
  // source (textmap.ts, loaded with the editor).
  const [mark, setMark] = useState<Mark | null>(null)
  const onCaret = useMemo(() => (line: string) => {
    void Promise.all([previewer.textmap(), import('./textmap')]).then(([pages, m]) => setMark(m.runFor(pages, line)))
  }, [previewer])
  const onPick = (page: number, x: number, y: number) => {
    void Promise.all([previewer.textmap(), import('./textmap')]).then(([pages, m]) => {
      const run = m.runAt(pages[page] ?? [], x, y)
      if (!run) return
      if (!editing) startEditing()
      setTab('write')
      setMark({ page, run })
      // The editor may still be opening (a click while viewing).
      const reveal = (tries: number) => {
        if (editor.current) editor.current.reveal(run.text)
        else if (tries > 0) setTimeout(() => reveal(tries - 1), 100)
      }
      reveal(50)
    })
  }

  // The saved text is compiled as it loads; while editing, every change
  // (onText below, with no render of this screen).
  useEffect(() => {
    if (file && fonts) previewer.update(file.text)
  }, [file, fonts, previewer])

  const startEditing = () => {
    if (!file || !editable) return
    setTab('write')
    setEditing(true)
    // Bibliographies kept from References are brought up to date for
    // the person who edits (Cite.tsx).
    void citing().then((m) => m.refreshBibliographies(item.id, previewer, () => editor.current?.text() ?? file?.text ?? ''))
  }
  const stopEditing = () => {
    setEditing(false)
    if (latest.current !== null) previewer.update(latest.current)
  }
  const onText = useMemo(() => (t: string) => {
    latest.current = t
    previewer.update(t)
  }, [previewer])
  const goto = (d: Diagnostic) => {
    if (!editing) startEditing()
    setTab('write')
    // The editor mounts on the next render when it was not open.
    requestAnimationFrame(() => editor.current?.goto(d.line, d.column))
  }

  // Once: View afterwards stays on the pages.
  const editAsked = useRef(edit)
  useEffect(() => {
    if (!editAsked.current || !file || !editable) return
    editAsked.current = false
    startEditing()
    // startEditing is made anew each render; the text's arrival decides.
  }, [file, editable])

  const showEditor = editing && (wide || tab === 'write')
  const showPreview = !editing || wide || tab === 'preview'
  const errors = compiled.diagnostics.filter((d) => d.severity === 'error')

  return (
    <div className="viewer md-viewer ty-viewer" role="dialog" aria-modal="true" aria-label={item.name}>
      <div className={inApp ? 'viewer-bar ty-app-bar' : 'viewer-bar'}>
        {!inApp && <IconButton icon="x" label="Close" ref={focusViewerClose} onClick={onClose} />}
        {!inApp && <span className="vname">{item.name}</span>}
        {editing ? (
          <>
            {offered('references') && <IconButton icon="quote" label="Cite" onClick={() => setCiteOpen(true)} />}
            <IconButton icon="eye" label="View" onClick={stopEditing} />
          </>
        ) : (
          editable && file && <IconButton icon="pencil" label="Edit" onClick={startEditing} />
        )}
        <ExportPDF item={item} dirty={false} more />
        {!inApp && <IconButton icon="info" label="Details" onClick={() => onDetails(item)} />}
        {!inApp && <IconButton icon="download" label="Download" disabled={!file} onClick={downloadSource} />}
      </div>
      {citeOpen && (
        <Suspense fallback={null}>
          <Cite onClose={() => setCiteOpen(false)} doc={item.id} folder={parent(item.path)} editor={editor} previewer={previewer} />
        </Suspense>
      )}
      <div className="viewer-stage md-stage editing">
        <TextReadAlert error={error} reload={reload} />
        {!file ? (error === null && <Loading />) : (
          <div className={`ty-layout${editing && wide ? ' wide' : ''}`}>
            {editing && !wide && (
              <div className="segmented ty-tabs" role="tablist" aria-label="Editor">
                <button role="tab" aria-selected={tab === 'write'} onClick={() => setTab('write')}>Write</button>
                <button role="tab" aria-selected={tab === 'preview'} onClick={() => setTab('preview')}>Preview</button>
              </div>
            )}
            {editing && (
              <div className="ty-source" hidden={!showEditor}>
                <Suspense fallback={<Loading />}>
                  <LivePane file={item.id} folder={parent(item.path)} onText={onText} onCaret={onCaret} diagnostics={compiled.diagnostics.filter((d) => d.file === item.name)} autoFocus={wide} handle={editor} />
                </Suspense>
                {errors.length > 0 && <Problems list={errors} main={item.name} onPick={goto} />}
              </div>
            )}
            {showPreview && (
              <div className="ty-side">
                {compiled.stopped && <p className="ty-stopped" role="status">{compiled.stopped}</p>}
                {!editing && errors.length > 0 && <Problems list={errors} main={item.name} onPick={editable ? goto : undefined} />}
                <Preview previewer={previewer} pages={compiled.pages} version={compiled.version} label="Preview" onPick={editable ? onPick : undefined} mark={editing ? mark : null} />
              </div>
            )}
          </div>
        )}
      </div>
    </div>
  )
}

// Problems is the quiet list of the compiler's errors, each a jump to its
// line (when the person may edit).
function Problems({ list, main, onPick }: { list: Diagnostic[]; main: string; onPick?: (d: Diagnostic) => void }) {
  return (
    <ul className="ty-problems" aria-label="Errors">
      {list.slice(0, 20).map((d, i) => {
        const where = `${d.file === main ? '' : d.file + ' '}${d.line}:${d.column}`
        return (
          <li key={i}>
            {onPick && d.file === main
              ? <button onClick={() => onPick(d)}><span className="ty-where">{where}</span>{d.message}</button>
              : <span><span className="ty-where">{where}</span>{d.message}</span>}
          </li>
        )
      })}
    </ul>
  )
}
