// Pages: thumbnails to move between pages and to organise them. Pick
// pages (click; shift-click for a run), then turn, delete, move (drag, or
// "Move to"), insert a blank page or another PDF's pages after them,
// copy them into a new PDF, or split the document into several. Also:
// reverse their order, crop them (a box drawn on a page, or margins),
// turn their content by any angle, fit them to A4 or Letter, and find
// the blank pages (picked, for a look before Delete).
import { lazy, Suspense, useCallback, useEffect, useRef, useState, type RefObject } from 'react'
import { Button, Dialog, ErrorText, Field, Loading, toast } from '../../ui/ui'
import { useFileDrop } from '../../lib/filedrop'
import { DropOverlay } from '../../ui/dropzone'
import { filesApi } from '../files/fapi'
import { join } from '../files/paths'
import { uniqueName } from '../files/names'
import { uploadFile } from '../files/upload'
import { pdfApi, folderOf } from './api'
import { PickFiles } from '../files/pick'
import { isPdfItem, recentPdfs } from './Pick'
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
  // The thumbnails near the panel's view are drawn (Thumb).
  const list = useRef<HTMLOListElement>(null)
  const watch = useNear(list)
  // A page's shape as the viewer lays it out (turned pages included), for
  // its thumbnail's box before it is drawn.
  const ratioOf = (p: number) => {
    const v = surface.viewer.getPageView(p - 1)?.viewport as { width: number; height: number } | undefined
    return v ? v.width / v.height : 120 / 155
  }
  // A page change is one step Undo takes back (the manual: "Undo takes
  // back each change"), as an edit's is.
  // Delete and Move go by the page's number, which is another page's once
  // one is done: a second press waits for the first.
  const moving = useRef(false)
  const run = async (ops: Parameters<typeof pdfApi.edit>[2]) => {
    const numbered = ops.some((o) => o.op === 'delete' || o.op === 'move')
    if (numbered && moving.current) return false
    moving.current ||= numbered
    try {
      const ok = await props.edit(ops)
      if (ok) setSel([])
      return ok
    } finally {
      if (numbered) moving.current = false
    }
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
        if (await run([{ op: 'insert', at: after + 1, file: it.id }])) toast(`Inserted; ${name} is saved beside it`)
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
      {/* What makes a new file is for a folder that takes one. */}
      {info.canCreate && <div className="pdf-row wrap">
        <Button icon="copy" onClick={async () => {
          try { if (await props.saved()) made((await pdfApi.extract(info.id, target)).files, 'Made') } catch (e) { setError(e) }
        }}>Copy to new PDF</Button>
        <Button icon="split" disabled={n < 2} onClick={() => setSplitting(true)}>Split…</Button>
      </div>}
      <ErrorText error={error} />
      <div className="pdf-thumbs-drop" {...zone.area}>
      {zone.over !== null && <DropOverlay text={`Insert after page ${zone.over || Math.max(...target)}`} />}
      {taking && <p className="muted" role="status">Inserting {taking}</p>}
      <ol className="pdf-thumbs" aria-label="Pages" ref={list}>
        {Array.from({ length: n }, (_, i) => i + 1).map((p) => (
          <li key={p} draggable={edit} onDragStart={() => setDragFrom(p)} onDragEnd={() => setDragFrom(null)} {...zone.target(String(p))}
            onDragOver={(e) => { e.preventDefault(); zone.target(String(p)).onDragOver(e) }}
            onDrop={(e) => { if (dragFrom !== null) drop(p); else zone.target(String(p)).onDrop(e) }}>
            <button type="button" className={`pdf-thumb${sel.includes(p) ? ' picked' : ''}${p === page ? ' current' : ''}`} aria-pressed={sel.includes(p)}
              aria-label={`Page ${p}`} onClick={(e) => pick(p, e)}>
              <Thumb doc={doc} page={p} ratio={ratioOf(p)} watch={watch} />
              <span>{p}</span>
            </button>
          </li>
        ))}
      </ol>
      </div>
      {inserting && <PickFiles title="Insert pages from" action="Insert" accept={isPdfItem} recent={recentPdfs} start={folderOf(info.path)} onClose={() => setInserting(false)}
        onPick={([it]) => { setInserting(false); void run([{ op: 'insert', at: Math.max(...target) + 1, file: it.id }]) }} />}
      {splitting && <SplitDialog pages={n} picked={sel} onClose={() => setSplitting(false)} onSplit={async (how) => {
        try {
          if (!(await props.saved())) return
          const r = await pdfApi.split(info.id, how)
          setSplitting(false)
          made(r.files, 'Split into')
        } catch (e) { setError(e) }
      }} />}
    </div>
  )
}

// Watch tells fn whether el is near the view (true) or far from it, until
// the function it answers is called.
type Watch = (el: Element, fn: (near: boolean) => void) => () => void

// useNear makes one observer for a list's thumbnails, its root the panel
// that scrolls them, so that those within a screen of the view are drawn
// before they come into it. One for all: a book of 4,500 pages had an
// observer per thumbnail.
function useNear(list: RefObject<HTMLElement | null>): Watch {
  const seen = useRef(new Map<Element, (near: boolean) => void>())
  const io = useRef<IntersectionObserver | null>(null)
  useEffect(() => () => io.current?.disconnect(), [])
  return useCallback((el, fn) => {
    io.current ??= new IntersectionObserver((es) => { for (const e of es) seen.current.get(e.target)?.(e.isIntersecting) },
      { root: scrollParent(list.current), rootMargin: '600px 0px' })
    seen.current.set(el, fn)
    io.current.observe(el)
    return () => { seen.current.delete(el); io.current?.unobserve(el) }
  }, [list])
}

// scrollParent is the nearest element above el that scrolls the list
// (the phone's sheet), or null for the window (on a computer the panel
// grows with its list and the page scrolls: an element that may scroll
// but holds it all would count every thumbnail as near).
function scrollParent(el: HTMLElement | null): HTMLElement | null {
  for (let p = el?.parentElement ?? null; p; p = p.parentElement) {
    const o = getComputedStyle(p).overflowY
    if ((o === 'auto' || o === 'scroll') && p.scrollHeight > p.clientHeight + 1) return p
  }
  return null
}

// Thumb is one page small: a box of the page's shape, with the page drawn
// in it while it is near the view. One that goes far out of view gives
// its pixels back: a book's every thumbnail kept a canvas once seen (4,500
// of them, 367 MB, after opening Pages on a long book).
function Thumb({ doc, page, ratio, watch }: { doc: Doc; page: number; ratio: number; watch: Watch }) {
  const ref = useRef<HTMLDivElement>(null)
  const [near, setNear] = useState(false)
  useEffect(() => watch(ref.current!, setNear), [watch])
  return (
    <div ref={ref} className="pdf-thumb-img" style={{ aspectRatio: String(ratio) }}>
      {near && <ThumbCanvas doc={doc} page={page} />}
    </div>
  )
}

// ThumbCanvas draws page 120 pixels wide (at the screen's density); its
// drawing is stopped and its pixels freed when it goes.
function ThumbCanvas({ doc, page }: { doc: Doc; page: number }) {
  const ref = useRef<HTMLCanvasElement>(null)
  useEffect(() => {
    const c = ref.current!
    let task: { cancel: () => void } | null = null
    let gone = false
    void doc.getPage(page).then((p) => {
      if (gone) return
      const base = p.getViewport({ scale: 1 })
      const vp = p.getViewport({ scale: (120 / base.width) * (devicePixelRatio || 1) })
      c.width = vp.width
      c.height = vp.height
      const t = p.render({ canvas: c, viewport: vp })
      task = t
      t.promise.catch(() => {})
    }, () => {})
    return () => {
      gone = true
      task?.cancel()
      c.width = 0
      c.height = 0
    }
  }, [doc, page])
  return <canvas ref={ref} width={120} height={155} />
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
