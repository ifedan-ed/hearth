// Pages: thumbnails to move between pages and to organise them. Pick
// pages (click; shift-click for a run), then turn, delete, move (drag, or
// "Move to"), insert a blank page or another PDF's pages after them,
// copy them into a new PDF, or split the document into several. Also:
// reverse their order, crop them (a box drawn on a page, or margins),
// turn their content by any angle, fit them to A4 or Letter, and find
// the blank pages (picked, for a look before Delete).
import { lazy, Suspense, useEffect, useRef, useState } from 'react'
import { Button, Dialog, ErrorText, Field, Loading, toast } from '../../ui/ui'
import { useFileDrop } from '../../lib/filedrop'
import { DropOverlay } from '../../ui/dropzone'
import { filesApi } from '../files/fapi'
import { join, uniqueName } from '../files/paths'
import { uploadFile } from '../files/upload'
import { pdfApi, folderOf } from './api'
import { PickFiles } from '../files/pick'
import { isPdfItem } from './Pick'
import type { Doc } from './viewer'
import { off, PanelHead, reasonFor, Refused, type PanelProps } from './Workspace'
import { JobStatus, useJob } from './tools/kit'

const CropForm = lazy(() => import('./tools/Crop'))
const TurnForm = lazy(() => import('./tools/Reframe').then((m) => ({ default: m.TurnForm })))
const FitForm = lazy(() => import('./tools/Reframe').then((m) => ({ default: m.FitForm })))

// The page tools that open a form under their button, one at a time.
type PageTool = 'crop' | 'turn' | 'fit'

export default function PagesPanel(props: PanelProps) {
  const { info, doc, surface, page, onClose } = props
  const job = useJob()
  const [tool, setTool] = useState<PageTool | null>(null)
  const toggle = (t: PageTool) => setTool(tool === t ? null : t)
  const [sel, setSel] = useState<number[]>([])
  const [anchor, setAnchor] = useState(0)
  const [dragFrom, setDragFrom] = useState<number | null>(null)
  const [inserting, setInserting] = useState(false)
  const [splitting, setSplitting] = useState(false)
  const [moveTo, setMoveTo] = useState('')
  const [error, setError] = useState<unknown>(null)
  const n = doc.numPages
  useEffect(() => setSel((s) => s.filter((p) => p <= n)), [n])
  const thumbs = useRef<HTMLOListElement>(null)
  useThumbs(thumbs, doc, n)

  const pick = (p: number, e: React.MouseEvent) => {
    surface.viewer.currentPageNumber = p
    if (e.shiftKey && anchor) {
      const [a, b] = [Math.min(anchor, p), Math.max(anchor, p)]
      setSel(Array.from({ length: b - a + 1 }, (_, i) => a + i))
    } else {
      setSel(sel.includes(p) ? sel.filter((x) => x !== p) : [...sel, p].sort((a, b) => a - b))
      setAnchor(p)
    }
  }
  const target = sel.length ? sel : [page]
  // A page change is a step like any other edit: the toolbar's Undo takes
  // it back when the server could save it as an addition to the file (a
  // turn, a move, a blank page; a deletion writes the file anew).
  const run = async (ops: Parameters<typeof pdfApi.edit>[2]) => {
    if (await props.edit(ops)) setSel([])
  }
  const made = (files: { name: string; path: string }[], what: string) => {
    toast(`${what}: ${files.map((f) => f.name).join(', ')}`)
  }
  const drop = (to: number) => {
    if (dragFrom === null) return
    const pages = sel.includes(dragFrom) ? sel : [dragFrom]
    setDragFrom(null)
    void run([{ op: 'move', pages, to }])
  }
  // The PDF's own security settings allow page changes (insert, delete,
  // turn by quarters, move, crop) and content changes (turn by any angle,
  // fit to paper) each on their own; what they refuse gives way to the
  // reason (Workspace.tsx).
  const noPages = reasonFor(info.restricted, 'pages'), noContent = reasonFor(info.restricted, 'content')
  const can = info.canEdit && info.editable
  const edit = can && !noPages
  // A PDF dragged from the computer onto the pages is inserted after the
  // page it is dropped on (after the picked pages when dropped between
  // them): it is uploaded beside this PDF first (a free name, resumable),
  // as the insert takes its pages from a file in Files.
  const [taking, setTaking] = useState('')
  const zone = useFileDrop((dt, key) => {
    const file = Array.from(dt.files).find((f) => f.type === 'application/pdf' || /\.pdf$/i.test(f.name))
    const after = key ? Number(key) : Math.max(...target)
    if (!file) { setError(new Error('Only a PDF can be inserted')); return }
    void (async () => {
      try {
        const dir = folderOf(info.path)
        const name = uniqueName(file.name, ((await filesApi.list(dir)).children ?? []).map((c) => c.name))
        setTaking(name)
        await uploadFile(file, join(dir, name), { overwrite: false, signal: new AbortController().signal, onProgress: () => {} })
        const it = await filesApi.stat(join(dir, name))
        await run([{ op: 'insert', at: after + 1, file: it.id }])
        toast(`Inserted; ${name} is saved beside it`)
      } catch (e) {
        setError(e)
      } finally {
        setTaking('')
      }
    })()
  }, edit && info.canCreate)

  return (
    <div className="pdf-panel-body">
      <PanelHead title="Pages" onClose={onClose} />
      {sel.length > 0 && <p className="muted">{sel.length} picked</p>}
      {can && <Refused reason={noPages} />}
      {edit && (
        <div className="pdf-row wrap">
          <Button icon="rotateLeft" onClick={() => void run([{ op: 'rotate', pages: target, degrees: 270 }])}>Left</Button>
          <Button icon="rotate" onClick={() => void run([{ op: 'rotate', pages: target, degrees: 90 }])}>Right</Button>
          <Button icon="trash" disabled={target.length >= n} onClick={() => void run([{ op: 'delete', pages: target }])}>Delete</Button>
          <Button icon="plus" onClick={() => void run([{ op: 'blank', at: Math.max(...target) + 1 }])}>Blank page</Button>
          <Button icon="pdf" onClick={() => setInserting(true)}>Insert PDF…</Button>
        </div>
      )}
      {edit && (
        <form className="pdf-row" onSubmit={(e) => { e.preventDefault(); const to = Number(moveTo); if (to >= 1 && to <= n) void run([{ op: 'move', pages: target, to }]) }}>
          <input className="pdf-input narrow" aria-label="Move to page" inputMode="numeric" placeholder="Page" value={moveTo} onChange={(e) => setMoveTo(e.target.value)} />
          <Button type="submit" icon="move" disabled={!moveTo}>Move to</Button>
        </form>
      )}
      {can && (
        <div className="pdf-row wrap">
          {edit && <Button icon="repeat" disabled={n < 2 || sel.length === 1} onClick={() => void props.edit([{ op: 'reverse', pages: sel.length > 1 ? sel : undefined }])}>Reverse</Button>}
          {edit && <Button icon="crop" aria-expanded={tool === 'crop'} onClick={() => toggle('crop')}>Crop…</Button>}
          <Button icon="rotate" aria-expanded={tool === 'turn'} onClick={() => toggle('turn')} {...off(noContent)}>Turn…</Button>
          <Button icon="resize" aria-expanded={tool === 'fit'} onClick={() => toggle('fit')} {...off(noContent)}>Fit to paper…</Button>
          <Button icon="search" busy={job.running === 'blank'} onClick={() => void job.run('blank', async (signal) => {
            const r = await pdfApi.blank(info.id, signal)
            setSel(r.blank)
            return r.blank.length ? `${r.blank.length} blank page${r.blank.length === 1 ? '' : 's'} picked` : 'No blank pages'
          })}>Find blank pages</Button>
        </div>
      )}
      <JobStatus job={job} what="blank" />
      {can && tool && (
        <Suspense fallback={<Loading />}>
          {tool === 'crop' && <CropForm {...props} picked={sel} onDone={() => setTool(null)} />}
          {tool === 'turn' && <TurnForm {...props} picked={sel} onDone={() => setTool(null)} />}
          {tool === 'fit' && <FitForm {...props} picked={sel} onDone={() => setTool(null)} />}
        </Suspense>
      )}
      <div className="pdf-row wrap">
        <Button icon="copy" disabled={!info.canCreate} onClick={async () => {
          try { made((await pdfApi.extract(info.id, target)).files, 'Made') } catch (e) { setError(e) }
        }}>Copy to new PDF</Button>
        <Button icon="split" disabled={!info.canCreate || n < 2} onClick={() => setSplitting(true)}>Split…</Button>
      </div>
      <ErrorText error={error} />
      <div className="pdf-thumbs-drop" {...zone.area}>
      {zone.over !== null && <DropOverlay text={`Insert after page ${zone.over || Math.max(...target)}`} />}
      {taking && <p className="muted" role="status">Inserting {taking}</p>}
      <ol className="pdf-thumbs" aria-label="Pages" ref={thumbs}>
        {Array.from({ length: n }, (_, i) => i + 1).map((p) => (
          <li key={p} draggable={edit} onDragStart={() => setDragFrom(p)} {...zone.target(String(p))}
            onDragOver={(e) => { e.preventDefault(); zone.target(String(p)).onDragOver(e) }}
            onDrop={(e) => { if (dragFrom !== null) drop(p); else zone.target(String(p)).onDrop(e) }}>
            <button type="button" className={`pdf-thumb${sel.includes(p) ? ' picked' : ''}${p === page ? ' current' : ''}`} aria-pressed={sel.includes(p)}
              aria-label={`Page ${p}`} onClick={(e) => pick(p, e)}>
              <canvas data-page={p} width={120} height={155} />
              <span>{p}</span>
            </button>
          </li>
        ))}
      </ol>
      </div>
      {inserting && <PickFiles title="Insert pages from" action="Insert" accept={isPdfItem} start={folderOf(info.path)} onClose={() => setInserting(false)}
        onPick={([it]) => { setInserting(false); void run([{ op: 'insert', at: Math.max(...target) + 1, file: it.id }]) }} />}
      {splitting && <SplitDialog pages={n} picked={sel} onClose={() => setSplitting(false)} onSplit={async (how) => {
        try {
          const r = await pdfApi.split(info.id, how)
          setSplitting(false)
          made(r.files, 'Split into')
        } catch (e) { setError(e) }
      }} />}
    </div>
  )
}

// useThumbs draws the thumbnails of the list as they come near the view
// and lets go of the ones far from it, so the panel of a 4,500-page PDF
// scrolled from end to end holds a few screens of small pictures, not
// one for every page (on a phone's sharp screen each is half a megabyte).
// One pair of observers for the whole list; a thumbnail that leaves
// before it is drawn is called off.
function useThumbs(list: React.RefObject<HTMLOListElement | null>, doc: Doc, n: number) {
  useEffect(() => {
    const root = list.current
    if (!root) return
    const drawn = new Map<HTMLCanvasElement, { done: boolean; cancel: () => void }>()
    // Its pixels go, its shape stays (set as it was drawn); WebKit frees
    // a canvas's memory only when it is resized.
    const letGo = (c: HTMLCanvasElement) => {
      drawn.get(c)?.cancel()
      drawn.delete(c)
      if (c.style.aspectRatio) { c.width = 0; c.height = 0 }
    }
    // Measured against the panel's own scrolling box (the side panel, the
    // phone's sheet): a margin around the window says nothing of what
    // that box has scrolled away.
    let scroller: HTMLElement | null = root.parentElement
    while (scroller && !/auto|scroll/.test(getComputedStyle(scroller).overflowY)) scroller = scroller.parentElement
    const near = new IntersectionObserver((entries) => {
      for (const e of entries) {
        const c = e.target as HTMLCanvasElement
        const d = drawn.get(c)
        if (!e.isIntersecting) { if (d && !d.done) letGo(c); continue }
        if (!d) drawn.set(c, drawThumb(doc, Number(c.dataset.page), c))
      }
    }, { root: scroller, rootMargin: '400px' })
    const far = new IntersectionObserver((entries) => {
      for (const e of entries) if (!e.isIntersecting && drawn.has(e.target as HTMLCanvasElement)) letGo(e.target as HTMLCanvasElement)
    }, { root: scroller, rootMargin: '2400px' })
    root.querySelectorAll('canvas').forEach((c) => { near.observe(c); far.observe(c) })
    return () => {
      near.disconnect()
      far.disconnect()
      for (const d of drawn.values()) d.cancel()
    }
  }, [doc, n])
}

// drawThumb draws page n small on its canvas; it says when it is done
// and how to call it off.
function drawThumb(doc: Doc, n: number, c: HTMLCanvasElement) {
  let task: { cancel: () => void } | null = null
  let stopped = false
  const out = { done: false, cancel: () => { stopped = true; task?.cancel() } }
  void (async () => {
    const p = await doc.getPage(n)
    if (stopped) return
    const base = p.getViewport({ scale: 1 })
    const vp = p.getViewport({ scale: (120 / base.width) * (devicePixelRatio || 1) })
    c.style.aspectRatio = `${base.width} / ${base.height}`
    c.width = vp.width
    c.height = vp.height
    const r = p.render({ canvas: c, viewport: vp })
    task = r
    await r.promise
    out.done = true
  })().catch(() => {})
  return out
}

// SplitDialog asks how to split: every N pages, before the picked pages,
// or into ranges typed as "1-3, 4-9".
function SplitDialog({ pages, picked, onClose, onSplit }: { pages: number; picked: number[]; onClose: () => void; onSplit: (how: { every?: number; before?: number[]; ranges?: [number, number][] }) => Promise<void> }) {
  const [how, setHow] = useState<'every' | 'before' | 'ranges'>(picked.length ? 'before' : 'every')
  const [every, setEvery] = useState('1')
  const [ranges, setRanges] = useState('')
  const [busy, setBusy] = useState(false)
  const parsed = ranges.split(',').map((r) => r.trim()).filter(Boolean).map((r) => {
    const [a, b] = r.split('-').map((x) => Number(x.trim()))
    return [a, b || a] as [number, number]
  })
  const okRanges = parsed.length > 0 && parsed.every(([a, b]) => a >= 1 && b >= a && b <= pages)
  const before = picked.filter((p) => p > 1)
  const valid = how === 'every' ? Number(every) >= 1 : how === 'before' ? before.length > 0 : okRanges
  return (
    <Dialog open title="Split" onClose={onClose}>
      <form className="stack" onSubmit={async (e) => {
        e.preventDefault()
        setBusy(true)
        await onSplit(how === 'every' ? { every: Number(every) } : how === 'before' ? { before } : { ranges: parsed })
        setBusy(false)
      }}>
        <fieldset className="choice block">
          <label><input type="radio" checked={how === 'every'} onChange={() => setHow('every')} /> Every few pages</label>
          <label><input type="radio" checked={how === 'before'} onChange={() => setHow('before')} disabled={!before.length} /> Before each picked page</label>
          <label><input type="radio" checked={how === 'ranges'} onChange={() => setHow('ranges')} /> Into ranges</label>
        </fieldset>
        {how === 'every' && <Field label="Pages in each file" inputMode="numeric" value={every} onChange={(e) => setEvery(e.target.value)} />}
        {how === 'before' && <p className="muted">New files start at pages {before.join(', ')}</p>}
        {how === 'ranges' && <Field label={`Ranges (of ${pages} pages)`} placeholder="1-3, 4-9" value={ranges} onChange={(e) => setRanges(e.target.value)} />}
        <div className="actions">
          <Button kind="ghost" onClick={onClose}>Cancel</Button>
          <Button kind="primary" type="submit" busy={busy} disabled={!valid}>Split</Button>
        </div>
      </form>
    </Dialog>
  )
}
