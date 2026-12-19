// The picture editor (opened with Edit in the viewer; this file and its
// styles load only then). Non-destructive: every save goes through the
// server (internal/pictures), which applies the edit to the original at
// full resolution and stores the result as a new version of the file or
// as a copy; the version before stays in the file's history. Save asks
// which (Maintainer, 2026-12-04): Replace (the picture before is kept as a
// version, and the toast's Undo puts it back) or Save as copy (a new
// file beside it).
//
// What is on screen is a live preview of the same edit (editState.ts
// says the order of the steps): the picture turned, flipped and
// straightened on a canvas, light and colour in WebGL (render.ts),
// drawings and redaction boxes as SVG on top, the crop as a window onto
// it, the watermark over that. On a phone the editor keeps to crop, turn,
// light and colour, and saving; the rest is on a computer.
import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { useMedia } from '../../../lib/media'
import { useBackCloses } from '../../../lib/viewport'
import { ask, Button, Dialog, ErrorText, Field, IconButton, Loading, toast, useAction } from '../../../ui/ui'
import { filesApi, urls, type Item } from '../fapi'
import { splitExt } from '../paths'
import { ownFormat, picturesApi, type PictureInfo } from './api'
import { Icon } from '../../../ui/icons'
import { change, changed, effectiveAdjust, frameSize, initialEdit, recipe, redo, start, undo, type Edit, type History, type Rect } from './editState'
import { Colourist, cpuColour, drawGeometry, render } from './render'
import { CropOverlay, MarkupLayer, Watermark } from './layers'
import { AdjustPanel, CropPanel, ExportPanel, FiltersPanel, MarkupPanel, WatermarkPanel, type Pen } from './panels'
import './editor.css'

type Tool = 'crop' | 'adjust' | 'filters' | 'markup' | 'watermark' | 'export'
const TOOLS: { id: Tool; label: string; icon: 'crop' | 'tune' | 'filters' | 'brush' | 'watermark' | 'resize'; phone: boolean }[] = [
  { id: 'crop', label: 'Crop', icon: 'crop', phone: true },
  { id: 'adjust', label: 'Adjust', icon: 'tune', phone: true },
  { id: 'filters', label: 'Filters', icon: 'filters', phone: true },
  { id: 'markup', label: 'Markup', icon: 'brush', phone: false },
  { id: 'watermark', label: 'Watermark', icon: 'watermark', phone: false },
  { id: 'export', label: 'Export', icon: 'resize', phone: false },
]
const PHONE_NOTE = 'hearth-picture-editor-note'

export default function Editor({ item, writable, onClose, onSaved }: { item: Item; writable: boolean; onClose: () => void; onSaved: (it: Item) => void }) {
  const phone = useMedia('(max-width: 720px)')
  const own = ownFormat(item)
  const [info, setInfo] = useState<PictureInfo | null>(null)
  const [src, setSrc] = useState<ImageBitmap | null>(null)
  const [error, setError] = useState<unknown>(null)
  const [hist, setHist] = useState<History>(() => start(initialEdit(own ?? 'jpeg')))
  const [tool, setTool] = useState<Tool>('crop')
  const [pen, setPen] = useState<Pen>({ kind: 'arrow', color: '#e53935', width: 6 })
  const [comparing, setComparing] = useState(false)
  const [saving, setSaving] = useState<'ask' | 'copy' | null>(null)
  const [note, setNote] = useState(() => phone && !seen())
  const e = hist.now
  const set = useCallback((patch: Partial<Edit>, merge = false) => setHist((h) => change(h, patch, merge)), [])

  // The picture's details and the copy the editor works on (the server's
  // 2048-pixel copy: upright, drawable by every browser, small enough for
  // a phone's memory).
  useEffect(() => {
    let live = true
    Promise.all([
      picturesApi.info(item.id),
      fetch(urls.preview(item.path, 2048) + '&v=' + encodeURIComponent(item.etag), { credentials: 'same-origin' })
        .then((r) => (r.ok ? r.blob() : Promise.reject(new Error(String(r.status))))).then((b) => createImageBitmap(b)),
    ]).then(([i, b]) => {
      if (!live) return
      setInfo(i)
      setSrc(b)
    }, (err) => live && setError(err))
    return () => { live = false }
  }, [item.id, item.path, item.etag])
  useEffect(() => { if (phone && !TOOLS.find((t) => t.id === tool)?.phone) setTool('crop') }, [phone, tool])

  const close = async () => {
    if (changed(hist) && !(await ask('Your changes have not been saved.', 'Discard changes'))) return
    onClose()
  }
  useBackCloses(true, () => {
    if (!changed(hist)) return onClose()
    void close()
    return false
  })
  useEffect(() => {
    const k = (ev: KeyboardEvent) => {
      const typing = ev.target instanceof HTMLInputElement || ev.target instanceof HTMLTextAreaElement
      if ((ev.ctrlKey || ev.metaKey) && ev.key.toLowerCase() === 'z' && !typing) {
        ev.preventDefault()
        setHist((h) => (ev.shiftKey ? redo(h) : undo(h)))
      } else if (ev.key === 'Escape' && !typing && !document.querySelector('dialog[open]')) void close()
    }
    addEventListener('keydown', k)
    return () => removeEventListener('keydown', k)
  })

  const save = useAction(async (copy: boolean, name?: string) => {
    if (!info) return
    const it = await picturesApi.edit(item.id, item.etag, recipe(e, info.width, info.height), { copy, name })
    setSaving(null)
    if (copy) toast(`Saved as ${it.name}`)
    else toast('Replaced', { label: 'Undo', run: () => void undoReplace(it) })
    onSaved(it)
  })
  // Replace is offered when the edit keeps the file's own format and the
  // person may write it; otherwise only a copy.
  const canReplace = writable && own !== null && e.output.format === own
  const canSave = changed(hist) || e.output.format !== own

  return (
    <div className="ed" role="dialog" aria-modal="true" aria-label={`Edit ${item.name}`}>
      <header className="ed-bar">
        <IconButton icon="x" label="Cancel" onClick={() => void close()} />
        <span className="ed-name">{item.name}</span>
        <IconButton icon="undo" label="Undo" disabled={!hist.past.length} onClick={() => setHist(undo)} />
        <IconButton icon="redo" label="Redo" disabled={!hist.future.length} onClick={() => setHist(redo)} />
        <button type="button" className={`icon-btn${comparing ? ' on' : ''}`} aria-label="Compare with the original" title="Compare with the original"
          onPointerDown={() => setComparing(true)} onPointerUp={() => setComparing(false)} onPointerLeave={() => setComparing(false)}
          onKeyDown={(k) => k.key === ' ' && setComparing(true)} onKeyUp={() => setComparing(false)}>
          <CompareIcon />
        </button>
        <span className="ed-spacer" />
        <Button kind="primary" icon="save" busy={save.busy} disabled={!info || !canSave}
          onClick={() => setSaving(canReplace ? 'ask' : 'copy')}>Save</Button>
      </header>
      {note && (
        <div className="ed-note" role="status">
          <span>Best on a computer</span>
          <IconButton icon="x" label="Close" onClick={() => { remember(); setNote(false) }} />
        </div>
      )}
      <ErrorText error={error || save.error} />
      <div className="ed-main">
        {!src || !info ? <div className="ed-stage"><Loading /></div> : info.animated
          ? <div className="ed-stage ed-none">Animated pictures cannot be edited</div>
          : <Canvas src={src} edit={e} tool={tool} pen={pen} comparing={comparing} set={set} />}
        <aside className="ed-panel" aria-label="Tools">
          <nav className="ed-tabs" role="tablist">
            {TOOLS.filter((t) => !phone || t.phone).map((t) => (
              <button key={t.id} type="button" role="tab" aria-selected={tool === t.id} className={tool === t.id ? 'on' : ''} onClick={() => setTool(t.id)}>
                <ToolIcon name={t.icon} /><span>{t.label}</span>
              </button>
            ))}
          </nav>
          <div className="ed-tool">
            {tool === 'crop' && <CropPanel edit={e} set={set} src={src} />}
            {tool === 'adjust' && <AdjustPanel edit={e} set={set} />}
            {tool === 'filters' && <FiltersPanel edit={e} set={set} src={src} />}
            {tool === 'markup' && <MarkupPanel pen={pen} setPen={setPen} edit={e} set={set} />}
            {tool === 'watermark' && <WatermarkPanel edit={e} set={set} />}
            {tool === 'export' && info && <ExportPanel item={item} info={info} edit={e} set={set} />}
          </div>
        </aside>
      </div>
      {saving === 'ask' && (
        <Dialog open title="Save" onClose={() => setSaving(null)}>
          <ErrorText error={save.error} />
          <div className="actions">
            <Button kind="ghost" type="button" onClick={() => setSaving('copy')}>Save as copy</Button>
            <Button kind="primary" type="button" busy={save.busy} onClick={() => void save.run(false)}>Replace</Button>
          </div>
        </Dialog>
      )}
      {saving === 'copy' && <SaveAs item={item} edit={e} busy={save.busy} error={save.error} onClose={() => setSaving(null)} onSave={(name) => void save.run(true, name)} />}
    </div>
  )
}

// undoReplace puts back the picture a Replace kept as the newest version.
async function undoReplace(it: Item) {
  try {
    const { versions } = await filesApi.versions(it.path)
    if (!versions.length) throw new Error('no version')
    await filesApi.restoreVersion(it.path, versions[0].id)
    toast('Put back')
  } catch {
    toast('Could not undo: the version is in the file\'s history')
  }
}

function seen(): boolean {
  try { return localStorage.getItem(PHONE_NOTE) === '1' } catch { return false }
}
function remember() {
  try { localStorage.setItem(PHONE_NOTE, '1') } catch { /* private mode: shown again next time */ }
}

// The tool icons come from the shared set (loaded with the app screens).
function ToolIcon({ name }: { name: Parameters<typeof Icon>[0]['name'] }) {
  return <Icon name={name} size={20} />
}
function CompareIcon() {
  return <Icon name="compare" />
}

// Canvas is the preview: the picture drawn as the edit says, fitted to
// the stage, with the tool's layer on top.
function Canvas({ src, edit, tool, pen, comparing, set }: {
  src: ImageBitmap; edit: Edit; tool: Tool; pen: Pen; comparing: boolean; set: (p: Partial<Edit>, merge?: boolean) => void
}) {
  const stage = useRef<HTMLDivElement>(null)
  const view = useRef<HTMLCanvasElement>(null)
  const geo = useMemo(() => document.createElement('canvas'), [])
  const colourist = useRef<Colourist | null | undefined>(undefined)
  const [box, setBox] = useState({ w: 0, h: 0 })
  const [frame, setFrame] = useState<[number, number]>(() => frameSize(edit, src.width, src.height))

  useEffect(() => {
    const el = stage.current!
    const ro = new ResizeObserver(() => setBox({ w: el.clientWidth, h: el.clientHeight }))
    ro.observe(el)
    return () => ro.disconnect()
  }, [])
  // Redrawn on the next frame after any change, at most once a frame.
  useEffect(() => {
    const id = requestAnimationFrame(() => {
      const out = view.current
      if (!out) return
      if (colourist.current === undefined) {
        try { colourist.current = new Colourist(out) } catch { colourist.current = null }
      }
      if (colourist.current) setFrame(render(src, edit, geo, colourist.current))
      else {
        // No WebGL2: the same steps on the CPU, through a 2D canvas.
        drawGeometry(src, edit, geo)
        cpuColour(geo, effectiveAdjust(edit), out)
        setFrame([geo.width, geo.height])
      }
      out.dataset.drawn = String(Date.now())
    })
    return () => cancelAnimationFrame(id)
  }, [src, edit, geo])

  const [fw, fh] = frame
  // The part on screen: all of it while cropping, else the crop.
  const r: Rect = tool === 'crop' || comparing ? { x: 0, y: 0, w: 1, h: 1 } : edit.crop
  const pad = 24
  const k = Math.min((box.w - pad * 2) / (r.w * fw), (box.h - pad * 2) / (r.h * fh)) || 0
  const vw = r.w * fw * k
  const vh = r.h * fh * k
  return (
    <div ref={stage} className="ed-stage">
      <div className="ed-view" style={{ width: vw, height: vh }}>
        <div className="ed-layer" style={{ width: fw * k, height: fh * k, left: -r.x * fw * k, top: -r.y * fh * k }}>
          <canvas ref={view} className="ed-canvas" style={{ visibility: comparing ? 'hidden' : 'visible' }} />
          {!comparing && <MarkupLayer edit={edit} frame={frame} active={tool === 'markup'} pen={pen} set={set} />}
          {tool === 'crop' && !comparing && <CropOverlay edit={edit} frame={frame} set={set} />}
        </div>
        {comparing && <Original src={src} />}
        {!comparing && tool !== 'crop' && edit.watermark && <Watermark mark={edit.watermark} w={vw} h={vh} />}
      </div>
    </div>
  )
}

// Original is the picture before any edit, fitted to the same box.
function Original({ src }: { src: ImageBitmap }) {
  const ref = useRef<HTMLCanvasElement>(null)
  useEffect(() => {
    const c = ref.current!
    c.width = src.width
    c.height = src.height
    c.getContext('2d')!.drawImage(src, 0, 0)
  }, [src])
  return <canvas ref={ref} className="ed-original" aria-label="Original" />
}

// SaveAs names the copy (the format's extension added).
function SaveAs({ item, edit, busy, error, onClose, onSave }: { item: Item; edit: Edit; busy: boolean; error: unknown; onClose: () => void; onSave: (name: string) => void }) {
  const ext = edit.output.format === 'jpeg' ? '.jpg' : `.${edit.output.format}`
  const [name, setName] = useState(`${splitExt(item.name)[0]} (edited)${ext}`)
  return (
    <Dialog open title="Save as copy" onClose={onClose}>
      <form onSubmit={(ev) => { ev.preventDefault(); if (name.trim()) onSave(name.trim()) }}>
        <Field label="Name" value={name} onChange={(ev) => setName(ev.target.value)} autoFocus />
        <ErrorText error={error} />
        <div className="actions">
          <Button kind="ghost" type="button" onClick={onClose}>Cancel</Button>
          <Button kind="primary" type="submit" busy={busy}>Save</Button>
        </div>
      </form>
    </Dialog>
  )
}
