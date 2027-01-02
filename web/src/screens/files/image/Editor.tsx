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
// it, the watermark over that. On a phone the editor keeps to resize, crop, rotate,
// light, colour, text, the colour picker and export. Markup and watermarks
// need the wider canvas. The Text tool (texts anywhere, memes) is a chunk
// of its own, loaded when it is opened.
//
// The layout (Maintainer, 2026-12-21: "Image edit screen not the best"): the
// shared editor bar on top (EditorBar, as the text and Markdown editors'),
// the tools as a rail (a column on the left on a computer, a row at the
// foot on a phone), the picture in the middle and the tool's panel with
// its name, and for Resize a foot that applies or cancels the new size.
// Save always asks, showing the size and file size before and after.
import { lazy, Suspense, useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import { useData } from '../../../lib/data'
import { useMedia } from '../../../lib/media'
import { useBackCloses } from '../../../lib/viewport'
import { ask, Button, Dialog, ErrorText, Field, IconButton, Loading, toast, useAction } from '../../../ui/ui'
import { EditorBar } from '../../../ui/editorbar'
import { can, filesApi, P, urls, type Item } from '../fapi'
import { parent, size as bytes } from '../paths'
import { splitExt } from '../names'
import { ownFormat, picturesApi, type PictureInfo } from './api'
import { Icon } from '../../../ui/icons'
import { change, changed, effectiveAdjust, frameSize, FULL, initialEdit, pictureSize, recipe, redo, start, undo, type Edit, type History, type PictureSize } from './editState'
import { Colourist, cpuColour, drawGeometry, render } from './render'
import { CropOverlay, MarkupLayer, Watermark } from './layers'
import { AdjustPanel, CropPanel, estimateText, ExportPanel, FiltersPanel, hexOf, limitError, PickerPanel, ResizePanel, RotatePanel, useEstimate, type Pen, type Picked } from './panels'
import type { Resize } from './resize'
import './editor.css'

const MarkupPanel = lazy(() => import('./markPanels').then((m) => ({ default: m.MarkupPanel })))
const WatermarkPanel = lazy(() => import('./markPanels').then((m) => ({ default: m.WatermarkPanel })))
const TextPanel = lazy(() => import('./TextTool').then((m) => ({ default: m.TextPanel })))
const TextLayer = lazy(() => import('./TextTool').then((m) => ({ default: m.TextLayer })))

type Tool = 'resize' | 'crop' | 'rotate' | 'adjust' | 'filters' | 'text' | 'markup' | 'watermark' | 'picker' | 'export'
const TOOLS: { id: Tool; label: string; icon: Parameters<typeof Icon>[0]['name']; phone: boolean }[] = [
  { id: 'resize', label: 'Resize', icon: 'resize', phone: true },
  { id: 'crop', label: 'Crop', icon: 'crop', phone: true },
  { id: 'rotate', label: 'Rotate', icon: 'rotate', phone: true },
  { id: 'adjust', label: 'Adjust', icon: 'tune', phone: true },
  { id: 'filters', label: 'Filters', icon: 'filters', phone: true },
  { id: 'text', label: 'Text', icon: 'text', phone: true },
  { id: 'markup', label: 'Markup', icon: 'brush', phone: false },
  { id: 'watermark', label: 'Watermark', icon: 'watermark', phone: false },
  { id: 'picker', label: 'Colour', icon: 'eyedropper', phone: true },
  { id: 'export', label: 'Export', icon: 'exportFile', phone: true },
]
// The panel's heading where the rail's short name says less.
const TITLES: Partial<Record<Tool, string>> = { rotate: 'Rotate and flip', text: 'Text and memes', picker: 'Colour picker', export: 'Export and compress' }

// The viewer and its shortcuts must stay out of reach, including when
// tabbing back past Cancel. Restore the viewer's focus on unmount.
function showEditor(dialog: HTMLDialogElement | null) {
  if (!dialog) return
  dialog.showModal()
  return () => dialog.close()
}

export default function Editor({ item, writable, first = 'resize', onClose, onSaved }: { item: Item; writable: boolean; first?: Tool; onClose: () => void; onSaved: (it: Item) => void }) {
  const phone = useMedia('(max-width: 720px)')
  const own = ownFormat(item)
  // Create belongs to the folder, not the file. On a shared mount check
  // it alongside the preview. Personal pictures need no extra request.
  const folder = useData(async () => !item.foreign || can(await filesApi.stat(parent(item.path)), P.create), [item.foreign, item.path])
  const canCopy = !item.foreign || folder.data === true
  const [info, setInfo] = useState<PictureInfo | null>(null)
  const [src, setSrc] = useState<ImageBitmap | null>(null)
  const [error, setError] = useState<unknown>(null)
  const [hist, setHist] = useState<History>(() => start(initialEdit(own ?? 'jpeg')))
  const [tool, setTool] = useState<Tool>(first)
  const [pen, setPen] = useState<Pen>({ kind: 'arrow', color: '#e53935', width: 6 })
  // The text the Text tool is on.
  const [chosen, setChosen] = useState('top')
  const [comparing, setComparing] = useState(false)
  const [saving, setSaving] = useState<'ask' | 'copy' | null>(null)
  // The colour picker's last colour and the ones before it.
  const [picked, setPicked] = useState<Picked | null>(null)
  const [picks, setPicks] = useState<Picked[]>([])
  const e = hist.now
  const plan = info && pictureSize(e, info.width, info.height)
  const set = useCallback((patch: Partial<Edit>, merge = false) => setHist((h) => change(h, patch, merge)), [])
  // The size Resize last applied: a size typed since then is a draft,
  // shown on the picture, that its foot applies or cancels.
  const [resizeBase, setResizeBase] = useState<Resize | null>(null)
  const draft = tool === 'resize' && e.resize !== resizeBase
  const choose = (t: Tool) => {
    if (t === 'resize' && tool !== 'resize') setResizeBase(e.resize)
    setTool(t)
  }
  const pick = useCallback((c: Picked) => {
    setPicked(c)
    setPicks((p) => [c, ...p.filter((x) => x.r !== c.r || x.g !== c.g || x.b !== c.b)].slice(0, 8))
  }, [])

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
  useEffect(() => { if (phone && !TOOLS.find((t) => t.id === tool)?.phone) setTool('resize') }, [phone, tool])

  const close = async () => {
    if (changed(hist) && !(await ask('Your changes have not been saved.', 'Discard changes'))) return
    onClose()
  }
  useBackCloses(true, () => {
    if (!changed(hist)) return onClose()
    void close()
    return false
  }, true)

  const save = useAction(async (copy: boolean, name?: string) => {
    if (!info || info.animated || !plan || plan.error) return
    const it = await picturesApi.edit(item.id, item.etag, recipe(e, info.width, info.height), { copy, name })
    setSaving(null)
    if (copy) toast(`Saved as ${it.name}`)
    else toast('Replaced', { label: 'Undo', run: () => void undoReplace(it) })
    onSaved(it)
  })
  // Replace is offered when the edit keeps the file's own format and the
  // person may write it; otherwise only a copy.
  const canReplace = writable && own !== null && e.output.format === own
  const canSave = (changed(hist) || e.output.format !== own) && !limitError(e.output)

  if (item.foreign && folder.data === null && !folder.error) return <Loading />
  // Animated WebP, PNG and AVIF can reach Edit. Keep every tool closed,
  // including Export, which would otherwise request a still-frame estimate.
  if (info?.animated || (!canCopy && (!writable || own === null))) {
    return (
      <Dialog open title="Read only" onClose={onClose}>
        {info?.animated ? <p>Animated pictures cannot be edited.</p>
          : folder.error ? <ErrorText error={folder.error} /> : <p>You cannot save changes or copies in this folder.</p>}
        <div className="actions"><Button onClick={onClose}>Back to photo</Button></div>
      </Dialog>
    )
  }

  const current = TOOLS.find((t) => t.id === tool)!
  const status = save.busy ? 'Saving…' : changed(hist) ? 'Unsaved changes' : 'No changes'
  return (
    <dialog ref={showEditor} className="ed" data-surface="dialog" aria-label={`Edit ${item.name}`}
      onCancel={(ev) => {
        if (ev.target !== ev.currentTarget) return
        ev.preventDefault()
        void close()
      }}
      onKeyDown={(ev) => {
        if (!(ev.target instanceof Element) || ev.target.closest('dialog') !== ev.currentTarget) return
        if (ev.target instanceof HTMLInputElement || ev.target instanceof HTMLTextAreaElement) return
        if ((ev.ctrlKey || ev.metaKey) && ev.key.toLowerCase() === 'z') {
          ev.preventDefault()
          setHist((h) => (ev.shiftKey ? redo(h) : undo(h)))
        }
      }}>
      <div className="ed-bar" data-surface="toolbar">
        <EditorBar
          lead={<IconButton icon="x" label="Close" onClick={() => void close()} />}
          title={<>
            <Icon name="image" size={24} />
            <span className="ed-name" title={item.name}>{item.name}</span>
            <span className="ed-status" role="status">{status}</span>
          </>}>
          <div className="ed-history">
            <IconButton icon="undo" label="Undo" disabled={!hist.past.length} onClick={() => setHist(undo)} />
            <IconButton icon="redo" label="Redo" disabled={!hist.future.length} onClick={() => setHist(redo)} />
            <button type="button" className={`icon-btn${comparing ? ' on' : ''}`} aria-label="Compare with the original" title="Compare with the original"
              onPointerDown={() => setComparing(true)} onPointerUp={() => setComparing(false)} onPointerLeave={() => setComparing(false)}
              onPointerCancel={() => setComparing(false)} onBlur={() => setComparing(false)}
              onKeyDown={(k) => (k.key === ' ' || k.key === 'Enter') && setComparing(true)} onKeyUp={() => setComparing(false)}>
              <CompareIcon />
            </button>
          </div>
          {(canReplace || canCopy) && <Button kind="primary" icon="save" busy={save.busy} disabled={!info || info.animated || !!plan?.error || !canSave}
            onClick={() => { setResizeBase(e.resize); setSaving(canReplace ? 'ask' : 'copy') }}>Save</Button>}
        </EditorBar>
      </div>
      {!canCopy && !canReplace && <div className="ed-note" role="status">Keep the original format to replace this picture. This folder does not allow copies.</div>}
      <ErrorText error={error || save.error} />
      {plan?.error && tool !== 'resize' && (
        <div className="ed-note" role="alert">
          <span>{plan.error}</span>
          <Button kind="ghost" type="button" onClick={() => choose('resize')}>Resize</Button>
        </div>
      )}
      <div className={`ed-main ed-main-${tool}`}>
        <nav className="ed-rail" role="tablist" aria-label="Tool" aria-orientation={phone ? 'horizontal' : 'vertical'}>
          {TOOLS.filter((t) => !phone || t.phone).map((t) => (
            <button key={t.id} type="button" role="tab" aria-selected={tool === t.id} aria-label={t.label} className={tool === t.id ? 'on' : ''} onClick={() => choose(t.id)}>
              <ToolIcon name={t.icon} /><span aria-hidden>{t.label}</span>
              {t.id === 'resize' && tool !== 'resize' && e.resize && <span className="ed-rail-dot" aria-hidden />}
            </button>
          ))}
        </nav>
        {!src || !info || !plan ? <div className="ed-stage"><Loading /></div>
          : <Canvas src={src} info={info} plan={plan} edit={e} tool={tool} pen={pen} comparing={comparing} set={set} onPick={pick}>
            {tool === 'text' && !comparing && <Suspense fallback={null}><TextLayer edit={e} set={set} size={info} chosen={chosen} choose={setChosen} /></Suspense>}
          </Canvas>}
        <aside className={`ed-panel ed-panel-${tool}`} aria-label="Tools" data-surface="panel">
          <h2 className="ed-panel-head">{TITLES[tool] ?? current.label}</h2>
          <div className="ed-tool" key={tool}>
            <Suspense fallback={<Loading />}>
              {tool === 'resize' && plan && info && <ResizePanel item={item} info={info} edit={e} set={set} plan={plan} onApply={() => setResizeBase(e.resize)} />}
              {tool === 'crop' && info && <CropPanel edit={e} set={set} info={info} onResize={() => choose('resize')} />}
              {tool === 'rotate' && <RotatePanel edit={e} set={set} />}
              {tool === 'adjust' && <AdjustPanel edit={e} set={set} />}
              {tool === 'filters' && <FiltersPanel edit={e} set={set} src={src} />}
              {tool === 'text' && info && <TextPanel edit={e} set={set} size={info} chosen={chosen} choose={setChosen} />}
              {tool === 'markup' && <MarkupPanel pen={pen} setPen={setPen} edit={e} set={set} />}
              {tool === 'watermark' && <WatermarkPanel edit={e} set={set} />}
              {tool === 'picker' && <PickerPanel picked={picked} history={picks} onChoose={setPicked} />}
              {tool === 'export' && info && plan && <ExportPanel item={item} info={info} edit={e} set={set} plan={plan} />}
            </Suspense>
          </div>
          {tool === 'resize' && (
            <div className="ed-tool-foot">
              <span className="ed-foot-state" role="status">{draft ? 'Not applied' : e.resize && plan && !plan.error ? `${plan.width} × ${plan.height} px` : ''}</span>
              <Button kind="ghost" type="button" disabled={!draft} onClick={() => set({ resize: resizeBase })}>Cancel</Button>
              <Button kind="primary" type="button" disabled={!draft || !!plan?.error} onClick={() => setResizeBase(e.resize)}>Apply</Button>
            </div>
          )}
        </aside>
      </div>
      {saving === 'ask' && info && plan && (
        <Dialog open title="Save" onClose={() => setSaving(null)}>
          <SaveSummary item={item} info={info} edit={e} plan={plan} />
          <p className="muted ed-save-note">Replace keeps the current picture in Versions.</p>
          <ErrorText error={save.error} />
          <div className="actions">
            <Button kind="ghost" type="button" onClick={() => setSaving(null)}>Cancel</Button>
            {/* Someone who came for a meme keeps their photo unless they
                choose not to: the copy is the highlighted answer there. */}
            {(first === 'text' && canCopy ? ['replace', 'copy'] : ['copy', 'replace']).map((k, i) => k === 'copy'
              ? canCopy && <Button key={k} kind={i ? 'primary' : 'secondary'} type="button" onClick={() => setSaving('copy')}>Save as copy</Button>
              : <Button key={k} kind={i ? 'primary' : 'secondary'} type="button" busy={save.busy} onClick={() => void save.run(false)}>Replace</Button>)}
          </div>
        </Dialog>
      )}
      {saving === 'copy' && info && plan && <SaveAs item={item} info={info} edit={e} plan={plan} busy={save.busy} error={save.error} onClose={() => setSaving(null)} onSave={(name) => void save.run(true, name)} />}
    </dialog>
  )
}

// SaveSummary is what Save will write, before and after: the size in
// pixels and the file's format and size (measured by the server).
function SaveSummary({ item, info, edit, plan }: { item: Item; info: PictureInfo; edit: Edit; plan: PictureSize }) {
  const est = useEstimate(item, info, edit, plan)
  const fmt = edit.output.format === 'jpeg' ? 'JPEG' : edit.output.format.toUpperCase().replace('WEBP', 'WebP')
  const out = typeof est === 'object' && est ? est : null
  return (
    <dl className="ed-summary" data-testid="save-summary">
      <dt>Size</dt>
      <dd>{info.width} × {info.height} → <strong>{out ? `${out.width} × ${out.height}` : `${plan.width} × ${plan.height}`} px</strong></dd>
      <dt>File</dt>
      <dd>{bytes(item.size)} → <strong>{fmt} · {estimateText(est)}</strong></dd>
    </dl>
  )
}

// undoReplace puts back the picture a Replace kept as the newest version,
// unless somebody saved over the edited one since: the newest is then
// another.
async function undoReplace(it: Item) {
  try {
    if ((await filesApi.stat(it.path)).etag !== it.etag) throw new Error('changed')
    const { versions } = await filesApi.versions(it.path)
    if (!versions.length) throw new Error('no version')
    await filesApi.restoreVersion(it.path, versions[0].id)
    toast('Put back')
  } catch {
    toast('Could not undo: the version is in the file\'s history')
  }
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
function Canvas({ src, info, plan, edit, tool, pen, comparing, set, onPick, children }: {
  src: ImageBitmap; info: PictureInfo; plan: PictureSize; edit: Edit; tool: Tool; pen: Pen; comparing: boolean; set: (p: Partial<Edit>, merge?: boolean) => void
  onPick: (c: Picked) => void; children: ReactNode
}) {
  const stage = useRef<HTMLDivElement>(null)
  const view = useRef<HTMLCanvasElement>(null)
  const geo = useMemo(() => document.createElement('canvas'), [])
  const colourist = useRef<Colourist | null | undefined>(undefined)
  const [box, setBox] = useState({ w: 0, h: 0 })
  const frame = frameSize(edit, info.width, info.height)

  useEffect(() => {
    const el = stage.current!
    // On the next frame: drawn at once, a tool's panel arriving in the same
    // frame sizes the stage again, which the browser reports as an error.
    const ro = new ResizeObserver(() => requestAnimationFrame(() => setBox({ w: el.clientWidth, h: el.clientHeight })))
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
      if (colourist.current) render(src, edit, geo, colourist.current)
      else {
        // No WebGL2: the same steps on the CPU, through a 2D canvas.
        drawGeometry(src, edit, geo)
        cpuColour(geo, effectiveAdjust(edit), out)
      }
      out.dataset.drawn = String(Date.now())
    })
    return () => cancelAnimationFrame(id)
    // Size, crop and marks only change the layout over this canvas. Keep
    // the same pixels while typing dimensions, including on the CPU path.
  }, [src, edit.turns, edit.flipH, edit.flipV, edit.straighten, edit.angle, edit.angleFill, edit.adjust, edit.filter, geo]) // eslint-disable-line react-hooks/exhaustive-deps

  // The colour picker reads the preview as drawn (the edit applied), one
  // pixel at a time; the loupe follows the pointer on a computer.
  const sampler = useMemo(() => document.createElement('canvas').getContext('2d', { willReadFrequently: true }), [])
  const [loupe, setLoupe] = useState<{ x: number; y: number; c: Picked } | null>(null)
  const sample = (ev: { clientX: number; clientY: number }): Picked | null => {
    const out = view.current
    if (!out || !sampler || !out.width) return null
    const r = out.getBoundingClientRect()
    const fx = (ev.clientX - r.left) / r.width
    const fy = (ev.clientY - r.top) / r.height
    if (fx < 0 || fy < 0 || fx >= 1 || fy >= 1) return null
    sampler.canvas.width = 1
    sampler.canvas.height = 1
    sampler.clearRect(0, 0, 1, 1)
    sampler.drawImage(out, Math.floor(fx * out.width), Math.floor(fy * out.height), 1, 1, 0, 0, 1, 1)
    const [cr, cg, cb, ca] = sampler.getImageData(0, 0, 1, 1).data
    return ca ? { r: cr, g: cg, b: cb, a: ca } : null
  }
  const stageAt = (ev: { clientX: number; clientY: number }) => {
    const r = stage.current!.getBoundingClientRect()
    return { x: ev.clientX - r.left, y: ev.clientY - r.top }
  }

  // The window around the picture clips the selection before the padding
  // is shown. Scaling this window also scales every mark in the picture.
  // Never allocate a canvas the size of the file someone is exporting.
  const full = tool === 'crop' || tool === 'rotate' || comparing
  const r = full ? FULL : plan.selection
  const [fw, fh] = comparing ? [info.width, info.height] : frame
  const w = full ? fw : plan.width
  const h = full ? fh : plan.height
  const im = full ? { x: 0, y: 0, w, h } : plan.image
  // Fit paints the chosen background before encoding. Otherwise JPEG
  // flattens transparency onto white (imageops/src/encode.rs).
  const backgroundColor = full ? undefined : plan.fill ?? (edit.output.format === 'jpeg' ? '#ffffff' : undefined)
  const caption = tool === 'resize' && !comparing
  const k = Math.max(0, Math.min((box.w - 48) / w, (box.h - (caption ? 80 : 48)) / h))
  const layerW = im.w * k / r.w
  const layerH = im.h * k / r.h
  return (
    <div ref={stage} className="ed-stage">
      <div className="ed-view" style={{ width: w * k, height: h * k, backgroundColor,
        overflow: tool === 'crop' ? 'visible' : undefined }}>
        <div className="ed-image" style={{ left: im.x * k, top: im.y * k, width: im.w * k, height: im.h * k }}>
          <div className="ed-layer" style={{ width: layerW, height: layerH, left: -r.x * layerW, top: -r.y * layerH }}>
            <canvas ref={view} className="ed-canvas" style={{ visibility: comparing ? 'hidden' : 'visible' }} />
            {!comparing && <MarkupLayer edit={edit} frame={frame} active={tool === 'markup'} pen={pen} set={set} />}
            {children}
          </div>
          {!full && edit.watermark && <Watermark mark={edit.watermark} w={plan.source.width} h={plan.source.height} scaledWidth={im.w * k} scaledHeight={im.h * k} />}
        </div>
        {/* Crop uses the whole frame. Its handles extend past the image clip. */}
        {tool === 'crop' && !comparing && <CropOverlay edit={edit} frame={frame} set={set} />}
        {comparing && <Original src={src} />}
        {tool === 'picker' && !comparing && (
          <div className="ed-pick" data-testid="picker"
            onPointerMove={(ev) => {
              if (ev.pointerType !== 'mouse') return
              const c = sample(ev)
              setLoupe(c ? { ...stageAt(ev), c } : null)
            }}
            onPointerLeave={() => setLoupe(null)}
            onClick={(ev) => { const c = sample(ev); if (c) onPick(c) }} />
        )}
      </div>
      {tool === 'picker' && loupe && (
        // Placed at the pointer: the position and colour are data.
        <div className="ed-loupe" style={{ left: loupe.x, top: loupe.y }} aria-hidden>
          <span style={{ background: hexOf(loupe.c) }} />{hexOf(loupe.c)}
        </div>
      )}
      {caption && (
        <div className="ed-size-caption">
          <span>Original {info.width} × {info.height} px</span>
          <span aria-hidden>→</span>
          <output aria-label="Result size">{plan.error ? '–' : `${plan.width} × ${plan.height} px`}</output>
        </div>
      )}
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
function SaveAs({ item, info, edit, plan, busy, error, onClose, onSave }: { item: Item; info: PictureInfo; edit: Edit; plan: PictureSize; busy: boolean; error: unknown; onClose: () => void; onSave: (name: string) => void }) {
  const ext = edit.output.format === 'jpeg' ? '.jpg' : `.${edit.output.format}`
  const [name, setName] = useState(`${splitExt(item.name)[0]} (edited)${ext}`)
  return (
    <Dialog open title="Save as copy" onClose={onClose}>
      <form className="stack" onSubmit={(ev) => { ev.preventDefault(); if (name.trim()) onSave(name.trim()) }}>
        <SaveSummary item={item} info={info} edit={edit} plan={plan} />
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
