// Editing a PDF's text in place (docs/decisions.md, "Editing PDF text in
// place"): in the workspace's text mode, the block under the pointer gets
// a faint outline, a click puts the caret where it landed, and typing,
// selecting, copying, pasting, bold and italic happen on the page. Each
// keystroke is laid out by the PDF engine itself (./worker.ts, the
// rewrite saving runs), and the draft is drawn as the PDF renderer draws
// the draft's own copy of the file, over the page drawn without that
// block, so what is seen while typing is what is saved. Leaving the block
// saves it as one change.
//
// The page's text is never hidden unless its replacement is drawn: a
// draft the renderer could not draw, every row of it, is not shown (the
// page keeps its own text and the block says so in one line, while the
// person's text is kept and can still be saved); a layout that failed
// shows no draft either; an engine that broke is started again and the
// block opened again once, and only then is editing it given up
// (failure below).
//
// Nothing is drawn over text that is not being edited: outlines lie
// outside the block's ink box (the glyphs' full reach, from the engine),
// never on its letters.
//
// On touch screens it is the same editing, in place (Maintainer, 2026-11-30:
// "can edit be directly and smoother?"): a tap opens the block where it
// is, the keyboard comes up at once (the field is always there, unseen,
// and takes the focus inside the tap, which is the only way iOS opens the
// keyboard), the view zooms in once when the text is too small to edit and
// keeps the line being edited above the keyboard, and a slim bar on the
// keyboard holds Cancel, Bold, Italic and Done (.pdf-te-touchbar). A finger acts on
// a tap, never as it touches down: a swipe that scrolls opens nothing.
//
// The layer is the Edit mode's text part (Workspace): a press over no
// block goes to the workspace (onMiss), which selects a picture there or
// starts new text.
import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import type { PDFViewer } from 'pdfjs-dist/web/pdf_viewer.mjs'
import { Icon } from '../../../ui/icons'
import { keyboardInset } from '../../../lib/viewport'
import { EngineBroke, type Engine } from './engine'
import {
  caretAt, centredRows, draggedFrame, drawable, inRegular, offsetAt, paragraphAt, restyle, rowEdge, rows, runs, runsInto, selectionQuads, singleRow, styleOf, union,
  vertical, widened, wordAt, type Box, type Draft, type Frame, type Style, type TextBlock, type TextLine, type Variants,
} from './model'
import { onFormField } from '../widgets'
import './textedit.css'

// What the workspace gives the layer.
export type TextLayerProps = {
  viewer: PDFViewer
  scroll: HTMLElement
  engine: Engine
  // url is the open version's address (the worker reads the same bytes);
  // id the file, for the page backgrounds.
  url: string
  id: number
  etag: string
  // phone: a touch screen (the bar on the keyboard instead of the toolbar's styles; the
  // keyboard and the view kept in step, above).
  phone: boolean
  // save writes one block (Workspace: the server's edit_block, an undo
  // step); it resolves true when saved, or the server's words when it
  // refused the rewrite (shown at the block; nothing was saved).
  save: (op: BlockSave) => Promise<boolean | string>
  // tick changes when pages are laid out or drawn again.
  tick: number
  // finisher is given the layer's way to save the block being edited
  // before the workspace leaves text editing (false: the person still has
  // to answer a question at the block).
  finisher: { current: (() => Promise<boolean>) | null }
  // onEditing says when a block opens and when editing it ends (the
  // workspace puts away what else was selected; the phone's workspace
  // makes room for the bar on the keyboard), and whether the open block
  // has changes to save (the workspace's Save saves them).
  onEditing: (open: boolean, changed: boolean) => void
  // onMiss is told about the pointer where it is over no block (the Edit
  // mode's pictures and new text take it there): press false as it
  // moves (null over a block), true for a press with no block open.
  onMiss: (at: { page: number; p: [number, number] } | null, press: boolean) => void
  // blocksOf is given the layer's way to read a page's blocks (read once
  // per version), for new text to look like the text near it.
  blocksOf: { current: ((page: number) => Promise<TextBlock[]>) | null }
  // firstPress is a press made before the layer was there (its engine was
  // still loading): acted on as soon as the page's blocks have come.
  firstPress: { current: { page: number; p: [number, number] } | null }
}

// BlockSave is one block's change as the server takes it (pdfops edit_block).
export type BlockSave = {
  op: 'edit_block'
  page: number
  paragraph: number
  before: string
  text: string
  ranges?: { range: number[]; font_resource?: string; font?: string; bold?: boolean; italic?: boolean }[]
  substitute?: boolean
  size?: number
  // The box the block was laid out in (Frame): kept on one row by
  // widening, or dragged by its handles.
  width?: number
  dx?: number
  align?: Frame['align']
}

// Editing is one block being edited.
type Editing = {
  // Which opening of a block this is (a count): the field is made anew for
  // each, and only for each. (Keyed by the file's version too, it was made
  // anew when the block before it saved, after it had taken the focus,
  // and typing went nowhere: Maintainer, 2026-11-29.)
  opened: number
  page: number
  block: TextBlock
  variants: Variants
  // The person's text and their bold and italic choices, per character.
  text: string
  styles: Style[]
  draft: Draft | null
  // The text, styles and size the draft was laid out for: the draft is
  // current only when they are the editing's own.
  laid: string
  // Agreed to a stand-in face for missing letters; agreed to overlap;
  // the size the block was shrunk to (whole block), if it was.
  substitute: boolean
  overlap: boolean
  size?: number
  // The box the block is laid out in, when the editor set it: widened to
  // keep a one-row block on one row (auto), or dragged by its handles.
  frame?: Frame
  auto?: boolean
  // The page drawn without the block, once it has come.
  background: string | null
  // Saving, or saved and waiting for the page to be drawn again.
  saving: boolean
}

// A page's placement in the layer (CSS pixels) and its scale.
type Place = { left: number; top: number; width: number; height: number; k: number; w: number; h: number }

export function TextLayer({ viewer, scroll, engine, url, id, etag, phone, save, tick, finisher, onEditing, onMiss, blocksOf: blocksOut, firstPress }: TextLayerProps) {
  const layer = useRef<HTMLDivElement>(null)
  const input = useRef<HTMLTextAreaElement>(null)
  const [blocks, setBlocks] = useState<Map<number, TextBlock[]>>(new Map())
  const loading = useRef(new Map<number, Promise<TextBlock[]>>())
  const [hover, setHover] = useState<{ page: number; index: number } | null>(null)
  const [edit, setEditState] = useState<Editing | null>(null)
  const editRef = useRef<Editing | null>(null)
  const setEdit = (e: Editing | null) => { editRef.current = e; setEditState(e) }
  const [sel, setSel] = useState<[number, number]>([0, 0])
  const [composing, setComposing] = useState<[number, number] | null>(null)
  const [notice, setNotice] = useState<string | null>(null)
  // A block that could not be edited here: where, and the line said at it.
  // It is not opened again in this version of the file.
  const [failure, setFailure] = useState<{ page: number; index: number; ink: Box; message: string } | null>(null)
  // The block last edited, where Enter on the pages goes on from.
  const last = useRef<{ page: number; index: number } | null>(null)
  // Where the pointer was last over a page, to outline its block once the
  // page's blocks have come.
  const pointer = useRef<{ page: number; p: [number, number] } | null>(null)
  // The x position kept while moving up and down rows.
  const keepX = useRef<number | undefined>(undefined)

  // A new version: the worker opens it; the blocks are read again.
  useEffect(() => {
    loading.current = new Map()
    setBlocks(new Map())
    setFailure(null)
    void engine.open(url)
  }, [url, engine])

  // blocksOf reads (once per version) the blocks of a page.
  const blocksOf = useCallback((page: number) => {
    const cache = loading.current
    let p = cache.get(page)
    if (!p) {
      p = engine.open(url).then(() => engine.blocks(page))
      cache.set(page, p)
      p.then((bs) => {
        if (cache === loading.current) setBlocks((m) => new Map(m).set(page, bs))
      }, () => cache.delete(page))
    }
    return p
  }, [engine, url])
  blocksOut.current = blocksOf

  // On a touch screen the blocks of the pages in view are read ahead, so a
  // tap knows at once whether it is on text and can give the field the
  // focus inside the tap (grab, below): read only when it came, it was
  // too late for iOS to open the keyboard.
  useEffect(() => {
    if (!phone) return
    const n = viewer.currentPageNumber
    for (const p of [n, n + 1, n - 1]) if (p >= 1 && p <= viewer.pagesCount) void blocksOf(p).catch(() => {})
  }, [phone, tick, blocksOf])

  // place is where page n sits in the layer, and how many CSS pixels a
  // point is: from the page element as drawn, never assumed.
  const place = useCallback((page: number): Place | null => {
    const v = viewer.getPageView(page - 1)
    const div = v?.div as HTMLElement | undefined
    const box = layer.current?.getBoundingClientRect()
    if (!div?.isConnected || !box) return null
    const r = div.getBoundingClientRect()
    const one = v.viewport.clone({ scale: 1 })
    return { left: r.left - box.left, top: r.top - box.top, width: r.width, height: r.height, k: r.width / one.width, w: one.width, h: one.height }
    // tick: pages move when laid out again.
  }, [viewer, tick])

  // The point under a pointer event, in view space of its page.
  const pointOf = (e: { clientX: number; clientY: number; target: EventTarget | null }) => {
    const div = (e.target as HTMLElement | null)?.closest?.('.page') as HTMLElement | null
    if (!div) return null
    const page = Number(div.dataset.pageNumber)
    const r = div.getBoundingClientRect()
    const one = viewer.getPageView(page - 1)?.viewport.clone({ scale: 1 })
    if (!one) return null
    const k = r.width / one.width
    return { page, p: [(e.clientX - r.left) / k, (e.clientY - r.top) / k] as [number, number] }
  }

  // The editable block at a point: the smallest whose ink box (and a
  // little room around it) holds it.
  const blockAt = (page: number, p: [number, number], list?: TextBlock[]) => {
    const bs = list ?? blocks.get(page)
    if (!bs) return null
    let best: TextBlock | null = null
    for (const b of bs) {
      if (b.refused) continue
      const pad = 2
      if (p[0] >= b.ink[0] - pad && p[0] <= b.ink[2] + pad && p[1] >= b.ink[1] - pad && p[1] <= b.ink[3] + pad) {
        if (!best || area(b.ink) < area(best.ink)) best = b
      }
    }
    return best
  }

  // Whether page n is shown upright (no /Rotate): only there is a box's
  // x the file's, as a frame's width and move are (model.ts, Frame).
  const pageUpright = (page: number) => (viewer.getPageView(page - 1)?.viewport.rotation ?? 0) % 360 === 0
  // The box that keeps a one-row block on one row (model.ts, widened).
  const blocksNow = useRef(blocks)
  blocksNow.current = blocks
  const widenedOn = (page: number, b: TextBlock) => {
    const w = viewer.getPageView(page - 1)?.viewport.clone({ scale: 1 }).width
    return w ? widened(b, (blocksNow.current.get(page) ?? []).filter((o) => o.index !== b.index && !o.invisible), w) : null
  }

  // A side of the block's box dragged by its handle: the box takes that
  // width (the person's own, no longer widened by itself), and the text
  // is laid out in it as the pointer moves.
  const dragSide = (ev: React.PointerEvent, side: 'left' | 'right') => {
    const e0 = editRef.current
    const pl = e0 && place(e0.page)
    if (!e0 || !pl || e0.saving) return
    ev.preventDefault()
    ev.stopPropagation()
    const el = ev.currentTarget as HTMLElement
    try { el.setPointerCapture(ev.pointerId) } catch { /* no such pointer */ }
    const box = layer.current!.getBoundingClientRect()
    // Where in the mark the pointer took hold, as a distance from the box's
    // side (the mark sits a little outside it, FrameHandles): the side then
    // follows the pointer from where it is, without a jump at the start.
    const sides = frameSides(e0.block, e0.frame)
    const grab = (ev.clientX - box.left - pl.left) / pl.k - (side === 'left' ? sides.left : sides.right)
    const move = (m: PointerEvent) => {
      const cur = editRef.current
      if (!cur || cur.block !== e0.block) return
      const x = (m.clientX - box.left - pl.left) / pl.k - grab
      const next = { ...cur, frame: draggedFrame(cur.block, cur.frame ?? null, side, x), auto: false }
      setEdit(next)
      void lay(next)
    }
    const up = () => { el.removeEventListener('pointermove', move); el.removeEventListener('pointerup', up); el.removeEventListener('pointercancel', up) }
    el.addEventListener('pointermove', move)
    el.addEventListener('pointerup', up)
    el.addEventListener('pointercancel', up)
  }

  // Touch screens (phone): the field, the keyboard and the view.
  //
  // spot places the unseen field at a point of the screen (client
  // pixels), kept inside the part the keyboard leaves: the browser then
  // never pans the whole page to show it (iOS does, for a field under the
  // keyboard), and its input method and selection handles appear by the
  // text. Before the keyboard is up, its top is guessed at a third of the
  // window down.
  const spot = (x: number, y: number) => {
    const t = input.current
    const l = layer.current
    if (!t || !l) return
    const sr = scroll.getBoundingClientRect()
    const vv = visualViewport
    const shown = vv && keyboardNow() > 0 ? vv.offsetTop + vv.height - 96 : sr.top + innerHeight / 3
    const lr = l.getBoundingClientRect()
    t.style.left = `${Math.min(Math.max(x, sr.left + 4), sr.right - 8) - lr.left}px`
    t.style.top = `${Math.min(Math.max(y, sr.top + 4), Math.max(sr.top + 4, shown)) - lr.top}px`
  }
  // grab gives the field the focus where a tap landed, inside the tap.
  // grabs counts them: a save that ends after a newer tap on text leaves
  // the keyboard up for it (letGo's since).
  const grabs = useRef(0)
  const grab = (x: number, y: number) => {
    const t = input.current
    if (!phone || !t) return
    grabs.current++
    spot(x, y)
    if (document.activeElement !== t) t.focus({ preventScroll: true })
  }
  // letGo takes the focus away again (the keyboard goes down), unless a
  // tap on text came after since (grabs then).
  const letGo = (since = grabs.current) => {
    const t = input.current
    if (phone && t && document.activeElement === t && grabs.current === since) t.blur()
  }
  // zoomTo zooms in on a block whose letters are too small to edit with
  // a finger (under 12 px on screen): to about 15 px, no wider than the
  // view, with the block at the view's left and a little below its top.
  // Once, as the block opens.
  //
  // A zoom this made is its own to change: while the view is still at it
  // (nobody pinched or zoomed since), the next block opened is fitted the
  // same way, out as well as in. Zoomed in for a short line (a title, the
  // authors), the view stayed there for the wide paragraph tapped next,
  // which then ran off the screen's right edge (Maintainer, 2026-12-06, an
  // iPhone). A zoom the person chose is left as it is.
  const autoZoom = useRef<number | null>(null)
  const zoomTo = (page: number, b: TextBlock) => {
    const pl = place(page)
    if (!pl || !pageUpright(page)) return
    const size = Math.max(...b.lines.map((l) => l.size), 1)
    const width = Math.max(1, b.ink[2] - b.ink[0])
    // The most the block can be zoomed to and still fit the view's width.
    const fit = (scroll.clientWidth - 24) / width
    const k = Math.min(15 / size, fit)
    const ours = autoZoom.current !== null && Math.abs(viewer.currentScale - autoZoom.current) < 1e-3
    // In: letters under 12 px, by more than a little. Out: only from a
    // zoom of ours, for a block wider than the view at it.
    const zoomIn = size * pl.k < 12 && k >= pl.k * 1.15
    const zoomOut = ours && pl.k > fit * 1.01
    if (!zoomIn && !zoomOut) return
    const one = viewer.getPageView(page - 1)?.viewport.clone({ scale: 1 })
    if (!one) return
    const [ux, uy] = one.convertToPdfPoint(Math.max(0, b.ink[0] - 12 / k), Math.max(0, b.ink[1] - 64 / k))
    viewer.scrollPageIntoView({ pageNumber: page, destArray: [null, { name: 'XYZ' }, ux, uy, (viewer.currentScale * k) / pl.k] })
    autoZoom.current = viewer.currentScale
  }

  // A press made while the engine was loading: the block there opens with
  // the caret where it landed, as a press now would.
  useEffect(() => {
    const at = firstPress.current
    if (!at) return
    firstPress.current = null
    void blocksOf(at.page).then((bs) => {
      const b = blockAt(at.page, at.p, bs)
      if (b) void begin(at.page, b, [offsetAt(b.lines, at.p), offsetAt(b.lines, at.p)])
      else onMiss(at, true)
    })
  }, [])

  // The version the block being saved was saved from: once the file's
  // version is another, the save is done and the block only waits for its
  // page to be drawn again (saved).
  // Compare with the version this listener handles. While the next one
  // renders, a press can still come to the old listener. It must keep the
  // press for the new version, whose worker will open the saved bytes.
  const savedFrom = useRef<string | null>(null)
  const saved = (e: Editing) => e.saving && savedFrom.current !== null && savedFrom.current !== url

  // A press kept while a block was being saved: once the save's new
  // version is here (or the save was refused and the block is open
  // again), it acts as a press would now.
  //
  // A press in the moment the new version's pages replace the old ones
  // (pdf.js takes the pages away as it is given the new document, and
  // puts them back a little later) has no page under it: it is kept by
  // its place on the screen (client), which the view keeps, and read
  // against the pages once they are back (a tick). It used to be
  // dropped (pdf-edit.spec "a click right after a save", phone, now and
  // then on GitHub: the tap's target was the scroller itself).
  type Kept = { page: number; p: [number, number] } | { client: [number, number] }
  const afterSave = useRef<Kept | null>(null)
  const saving = !!edit?.saving
  useEffect(() => {
    const kept = afterSave.current
    const e = editRef.current
    if (!kept || (e?.saving && !saved(e))) return
    let at: { page: number; p: [number, number] } | null
    if ('client' in kept) {
      const [x, y] = kept.client
      at = pointOf({ clientX: x, clientY: y, target: document.elementsFromPoint(x, y).find((el) => el.closest('.page')) ?? null })
      if (!at) {
        // Not back yet: the next tick looks again. Once the saved block
        // has closed (its page is drawn again) the press was off every
        // page, and is nothing.
        if (!e?.saving) { afterSave.current = null; letGo() }
        return
      }
    } else at = kept
    afterSave.current = null
    const to = at
    void blocksOf(to.page).then((bs) => {
      // A block opened meanwhile (the save was refused and its block is
      // still open, or the keyboard opened one): that is the newer act.
      if (editRef.current && !editRef.current.saving) return
      const b = blockAt(to.page, to.p, bs)
      if (b) void begin(to.page, b, [offsetAt(b.lines, to.p), offsetAt(b.lines, to.p)])
      else {
        if (!editRef.current) letGo()
        onMiss(to, true)
      }
    })
  }, [saving, url, tick])

  // The page's blocks came: outline the one under the pointer.
  useEffect(() => {
    const at = pointer.current
    if (!at || !blocks.has(at.page)) return
    const b = blockAt(at.page, at.p)
    setHover(b ? { page: at.page, index: b.index } : null)
  }, [blocks])

  // The current text's lines: the draft's once it has come, else the
  // block's own.
  const lines: TextLine[] = edit ? (edit.draft?.lines ?? edit.block.lines) : []
  const dirty = !!edit && dirtyOf(edit)

  // fail ends editing a block that cannot be edited here: the page keeps
  // its own text (nothing was drawn over it), the block says why in one
  // line, and it is not offered again in this version.
  const fail = useCallback((e: Editing, message: string) => {
    setFailure({ page: e.page, index: e.block.index, ink: e.block.ink, message })
    setEdit(null)
    setNotice(null)
    void engine.end().catch(() => {})
  }, [engine])

  // A block whose engine broke and was opened again (once per block).
  const reopened = useRef<TextBlock | null>(null)

  // lay requests the layout of the current text. A draft that cannot be
  // drawn is kept (it is what saving writes) but not shown (drawable).
  const lay = useCallback(async (e: Editing): Promise<void> => {
    let d: Draft | null
    try {
      d = await engine.layout(e.text, runs(e.styles), e.size, e.frame)
    } catch (err) {
      const cur = editRef.current
      if (!cur || cur.block !== e.block) return
      if (err instanceof EngineBroke) {
        // The worker was replaced and opened the version again: open the
        // block in it once more and lay the text out again.
        if (reopened.current === e.block) { fail(cur, 'This text cannot be edited here'); return }
        reopened.current = e.block
        try { await engine.begin(cur.page, cur.block.index) } catch { fail(cur, 'This text cannot be edited here'); return }
        const now = editRef.current
        if (now && now.block === e.block) return lay(now)
        return
      }
      // The engine refused this text: no draft is shown (the old one would
      // show other text than the field holds), and the block says why.
      setEdit({ ...cur, draft: null, laid: '' })
      setNotice((err as Error).message)
      return
    }
    const cur = editRef.current
    if (!d || !cur || cur.block !== e.block || cur.text !== e.text) return
    // A one-row block whose text no longer fits its row (or a centred block
    // of several rows, a title over its subtitle, one of whose rows no
    // longer fits): its box widens into the free room beside it (both ways
    // when centred), so each row stays one row, as in Acrobat; wrapping, and shrinking, are for when there
    // is no room. Once widened, the box stays for the rest of the editing.
    if (!cur.frame && (singleRow(cur.block) || centredRows(cur.block)) && pageUpright(cur.page) && rows(d.lines).length > rows(cur.block.lines).length) {
      const w = widenedOn(cur.page, cur.block)
      if (w) {
        const next = { ...cur, frame: w, auto: true }
        setEdit({ ...next, draft: d, laid: layKey(e) })
        return lay(next)
      }
    }
    setEdit({ ...cur, draft: d, laid: layKey(e) })
  }, [engine, fail])

  // begin starts editing a block, with the caret at offset (or a range).
  const openings = useRef(0)
  const begin = async (page: number, b: TextBlock, at: [number, number]) => {
    if (!(await finish())) return
    if (failure?.page === page && failure.index === b.index) return
    let started: { block: TextBlock; variants: Variants }
    try {
      started = await engine.begin(page, b.index)
    } catch (err) {
      setFailure({ page, index: b.index, ink: b.ink, message: err instanceof EngineBroke ? 'This text cannot be edited here' : (err as Error).message })
      return
    }
    setFailure(null)
    if (phone) zoomTo(page, started.block)
    last.current = { page, index: b.index }
    const e: Editing = { opened: ++openings.current, page, block: started.block, variants: started.variants, text: started.block.text, styles: Array(started.block.text.length).fill(null),
      draft: null, laid: '', substitute: false, overlap: false, background: null, saving: false }
    setEdit(e)
    setSel(at)
    setNotice(null)
    keepX.current = undefined
    // The page without this block, at the screen's sharpness, to draw drafts on.
    const pl = place(page)
    const dpi = Math.min(300, Math.max(72, Math.round((pl?.k ?? 1.5) * 72 * devicePixelRatio)))
    const bg = `/api/v1/pdf/${id}/background?page=${page}&paragraph=${b.index + 1}&dpi=${dpi}&v=${encodeURIComponent(etag)}`
    const img = new Image()
    img.onload = () => { const cur = editRef.current; if (cur && cur.block === e.block) setEdit({ ...cur, background: bg }) }
    img.src = bg
    focusAt.current = at
  }

  // A block just opened: its field takes the focus and the caret, once it
  // is on the page.
  // On a touch screen the one field stays and takes the block's text here
  // (it usually has the focus already, from the tap).
  const focusAt = useRef<[number, number] | null>(null)
  useLayoutEffect(() => {
    const at = focusAt.current
    const t = input.current
    if (!at || !t || !editRef.current) return
    focusAt.current = null
    if (phone) t.value = editRef.current.text
    if (document.activeElement !== t) t.focus({ preventScroll: true })
    t.setSelectionRange(at[0], at[1])
  })

  // finish saves the block being edited (if it changed) and ends editing.
  // False when the person still has to decide something at the block.
  // A second finish while one runs (Escape, then at once a press on other
  // text, while the last change is still being laid out) waits for the
  // first rather than saving the block twice.
  const finishing = useRef<Promise<boolean> | null>(null)
  const finish = (): Promise<boolean> => {
    if (!finishing.current) finishing.current = finishOnce().finally(() => { finishing.current = null })
    return finishing.current
  }
  const finishOnce = async (): Promise<boolean> => {
    const e = editRef.current
    if (!e) return true
    // Saving: not done yet; saved and waiting for the page's redraw: done.
    if (e.saving) return saved(e)
    if (!dirtyOf(e)) {
      setEdit(null)
      void engine.end()
      return true
    }
    if (!e.draft || e.laid !== layKey(e)) {
      // Wait for the layout of the last change, once.
      await lay(e)
      const now = editRef.current
      if (!now?.draft || now.laid !== layKey(now)) return false
      return finishOnce()
    }
    if (e.draft.missing && !e.substitute) { setNotice('missing'); return false }
    if (others(e).length > 0 && !e.overlap && e.size === undefined) { setNotice('overlap'); return false }
    savedFrom.current = url
    setEdit({ ...e, saving: true })
    const ok = await save({ op: 'edit_block', page: e.page, paragraph: e.block.index + 1, before: e.block.text, text: e.text,
      ranges: e.draft.save.length ? e.draft.save : undefined, substitute: e.substitute || undefined, size: e.size,
      ...(e.frame ? { width: e.frame.width, dx: e.frame.dx, ...(e.frame.align ? { align: e.frame.align } : {}) } : {}) })
    if (ok !== true) {
      setEdit({ ...e, saving: false })
      if (typeof ok === 'string') setNotice(ok)
      return false
    }
    void engine.end()
    return true
  }

  finisher.current = finish
  // Report the first change in the same commit as the input. If Back
  // arrives before a later render, it must already see the workspace's
  // history entry, even while the engine is laying out the paragraph.
  const open = !!edit
  const pending = !!edit && dirtyOf(edit) && !edit.saving
  useLayoutEffect(() => { onEditing(open, pending) }, [open, pending])

  // The blocks a draft runs into.
  const others = (e: Editing) => e.draft ? runsInto(e.draft.ink, e.block.ink, (blocks.get(e.page) ?? []).filter((b) => b.index !== e.block.index)) : []

  // Saved: the editor stays drawn until the page is drawn again from the
  // new version, so the old text never flashes back. Only that block is
  // closed: a block opened since (a press on other text saved this one)
  // stays open.
  useEffect(() => {
    const e = editRef.current
    if (e?.saving) {
      const done = () => { if (editRef.current?.opened === e.opened) setEdit(null) }
      const t = setTimeout(done, 4000)
      return () => clearTimeout(t)
    }
  }, [etag])
  useEffect(() => {
    const e = editRef.current
    if (e && saved(e) && blocks.size === 0) setEdit(null)
  }, [tick])

  // Pointer: hover outlines; a press in a block starts editing or moves
  // the caret; a press elsewhere saves and ends editing.
  const drag = useRef<{ anchor: number } | null>(null)
  // presses counts quick presses in one place (a pointer event's detail
  // is no click count): 1, 2 for a double and 3 for a triple click.
  const lastPress = useRef({ t: 0, x: 0, y: 0, n: 0 })
  // The kind of pointer that pressed last (a click from a tap carries no
  // pointerType in every browser).
  const lastDown = useRef('mouse')
  const presses = (ev: MouseEvent) => {
    const l = lastPress.current
    const again = ev.timeStamp - l.t < 500 && Math.hypot(ev.clientX - l.x, ev.clientY - l.y) < 5
    lastPress.current = { t: ev.timeStamp, x: ev.clientX, y: ev.clientY, n: again ? l.n + 1 : 1 }
    return lastPress.current.n
  }
  useEffect(() => {
    const move = (ev: PointerEvent) => {
      // A finger has no hover: outlining the block under it changed the
      // page under a tap, and iPhone Safari then takes the first tap as a
      // hover only (a second tap was needed to edit).
      if (ev.pointerType === 'touch') return
      // Over one of the PDF's form fields nothing is outlined: a press
      // there is the field's (widgets.ts).
      const field = onFormField(ev.target)
      const at = field ? null : pointOf(ev)
      pointer.current = at
      if (!at) { setHover(null); if (field && ev.pointerType === 'mouse') onMiss(null, false); return }
      if (!blocks.has(at.page)) void blocksOf(at.page)
      const b = blockAt(at.page, at.p)
      setHover(b ? { page: at.page, index: b.index } : null)
      if (ev.pointerType === 'mouse') onMiss(b || !blocks.has(at.page) ? null : at, false)
      const e = editRef.current
      if (drag.current && e && at.page === e.page && ev.buttons === 1) {
        const o = offsetAt(lines, at.p)
        const a = drag.current.anchor
        // A drag is no click: the next press starts counting again.
        if (o !== a) lastPress.current.n = 0
        input.current?.setSelectionRange(Math.min(a, o), Math.max(a, o), o < a ? 'backward' : 'forward')
        setSel([Math.min(a, o), Math.max(a, o)])
      }
    }
    // A press with a mouse acts at once (a drag selects); a finger's or a
    // pen's only once it is a tap (the click after it): a swipe that
    // scrolls the page opened the block it began on, with the keyboard.
    const down = (ev: PointerEvent) => {
      if (ev.pointerType === 'mouse') void press(ev)
    }
    const tap = (ev: MouseEvent) => {
      if (ev.detail > 0 && lastDown.current !== 'mouse') void press(ev)
    }
    const press = async (ev: MouseEvent) => {
      // Not a press on the page's other layers (Fill & Sign's places,
      // the Edit mode's picture and new text, this editor's own bar and
      // questions).
      // Nor one on the PDF's own form fields: a tick box or a field is
      // filled in the Edit mode as anywhere else (widgets.ts), and the
      // block being edited, if any, stays open.
      if (ev.button !== 0 || (ev.target as HTMLElement | null)?.closest('.pdf-shape, .pdf-te-bar, .pdf-te-note, .pdf-te-handle') || onFormField(ev.target)) return
      const at = pointOf(ev)
      const e = editRef.current
      if (!at) {
        // No page under it while a saved block's page is drawn again from
        // the new version: kept by its place (afterSave, above), with the
        // field's focus given now for a phone's keyboard, as for a tap
        // on text.
        if (e?.saving) {
          if (phone) grab(ev.clientX, ev.clientY)
          afterSave.current = { client: [ev.clientX, ev.clientY] }
        }
        return
      }
      // A press on the pages is the editor's (no text selection of the
      // page's own, no focus leaving the field), decided before waiting
      // for anything.
      if (!phone) ev.preventDefault()
      // A tap on text (or on a page whose blocks are still being read)
      // gives the field the focus now, inside the tap: iOS opens the
      // keyboard for no focus given later.
      const known = e?.saving ? undefined : blocks.get(at.page)
      if (phone && (!known || blockAt(at.page, at.p, known))) grab(ev.clientX, ev.clientY)
      if (e?.saving && !saved(e)) { afterSave.current = at; return }
      const bs = known ?? (await blocksOf(at.page))
      const b = blockAt(at.page, at.p, bs)
      if (e && !e.saving && at.page === e.page && b?.index === e.block.index) {
        // In the block being edited: caret, word, paragraph, or drag.
        const o = offsetAt(lines, at.p)
        const n = presses(ev)
        const range: [number, number] = n === 2 ? wordAt(e.text, o) : n >= 3 ? paragraphAt(e.text, o) : ev.shiftKey ? [Math.min(sel[0], o), Math.max(sel[1], o)] : [o, o]
        drag.current = n === 1 && !ev.shiftKey ? { anchor: o } : null
        input.current?.focus()
        input.current?.setSelectionRange(range[0], range[1])
        setSel(range)
        keepX.current = undefined
        return
      }
      // A press while the last block is being saved (Escape, Done, or a
      // press away from it a moment ago), or one on other text that saves
      // the open block first, is kept and acted on once that save's new
      // version is here, on its blocks (the engine opens the new version
      // under a block begun on the old one). It used to be dropped, and
      // only a second click edited (Maintainer, 2026-11-29).
      if (b && e && !e.saving && dirtyOf(e)) {
        afterSave.current = at
        void finish().then((ok) => { if (!ok) afterSave.current = null })
        return
      }
      if (b) {
        presses(ev)
        await begin(at.page, b, [offsetAt(b.lines, at.p), offsetAt(b.lines, at.p)])
        drag.current = phone ? null : { anchor: offsetAt(b.lines, at.p) }
        if (!editRef.current) letGo()
        return
      }
      // Off the block being edited: it is saved, and that is all this
      // press does (the keyboard goes once it is). Off every block: the
      // Edit mode's.
      if (e && !e.saving) {
        const since = grabs.current
        void finish().then((ok) => { if (ok) letGo(since) })
      }
      else {
        if (!editRef.current) letGo()
        onMiss(at, true)
      }
    }
    const seen = (ev: PointerEvent) => { lastDown.current = ev.pointerType }
    const up = () => { drag.current = null }
    // From the keyboard: with the pages focused, Enter opens the next
    // block of the current page (after the one last edited), Shift+Enter
    // the one before; Escape in a block saves it and comes back here.
    const key = async (ev: KeyboardEvent) => {
      if (ev.key !== 'Enter' || ev.target !== scroll || editRef.current) return
      ev.preventDefault()
      const page = viewer.currentPageNumber
      const bs = (blocks.get(page) ?? (await blocksOf(page))).filter((b) => !b.refused)
      if (bs.length === 0) return
      const was = last.current?.page === page ? bs.findIndex((b) => b.index === last.current!.index) : -1
      const b = bs[ev.shiftKey ? (was <= 0 ? bs.length - 1 : was - 1) : (was + 1) % bs.length]
      viewer.scrollPageIntoView({ pageNumber: page, destArray: [null, { name: 'XYZ' }, b.ink[0], ...viewTop(viewer, page, b.ink[1]), null] })
      await begin(page, b, [0, 0])
    }
    scroll.addEventListener('pointermove', move)
    scroll.addEventListener('pointerdown', seen, true)
    scroll.addEventListener('pointerdown', down)
    scroll.addEventListener('click', tap)
    scroll.addEventListener('keydown', key)
    addEventListener('pointerup', up)
    return () => {
      scroll.removeEventListener('pointermove', move)
      scroll.removeEventListener('pointerdown', seen, true)
      scroll.removeEventListener('pointerdown', down)
      scroll.removeEventListener('click', tap)
      scroll.removeEventListener('keydown', key)
      removeEventListener('pointerup', up)
    }
  })

  // The textarea's selection, followed as the browser changes it (keys,
  // clipboard, input methods).
  useEffect(() => {
    const f = () => {
      const t = input.current
      if (t && document.activeElement === t) setSel([t.selectionStart, t.selectionEnd])
    }
    document.addEventListener('selectionchange', f)
    return () => document.removeEventListener('selectionchange', f)
  }, [])

  // Typing: the text and its styles follow the field; the engine lays it out.
  const changed = (text: string) => {
    const e = editRef.current
    if (!e || e.saving) return
    const next = { ...e, text, styles: restyle(e.styles, e.text, text), draft: e.draft }
    setEdit(next)
    setNotice(null)
    void lay(next)
  }

  // The keys a field cannot do right on a page's rows: up, down, home and
  // end move by the rows the engine laid out; Escape saves and leaves;
  // the style keys toggle bold and italic.
  const onKey = (ev: React.KeyboardEvent<HTMLTextAreaElement>) => {
    const e = editRef.current
    const t = input.current
    if (!e || !t) return
    const mac = /Mac|iPhone|iPad/.test(navigator.platform)
    const mod = mac ? ev.metaKey : ev.ctrlKey
    const head = t.selectionDirection === 'backward' ? t.selectionStart : t.selectionEnd
    const anchor = t.selectionDirection === 'backward' ? t.selectionEnd : t.selectionStart
    const go = (to: number) => {
      ev.preventDefault()
      const a = ev.shiftKey ? anchor : to
      t.setSelectionRange(Math.min(a, to), Math.max(a, to), to < a ? 'backward' : 'forward')
      setSel([Math.min(a, to), Math.max(a, to)])
    }
    if (ev.key === 'Escape') { ev.preventDefault(); void finish().then((ok) => { if (ok) scroll.focus() }); return }
    if (mod && !ev.altKey && (ev.key === 'b' || ev.key === 'i')) { ev.preventDefault(); toggle(ev.key === 'b' ? 'bold' : 'italic'); return }
    if (ev.key === 'ArrowUp' || ev.key === 'ArrowDown') {
      if (mod) { go(ev.key === 'ArrowUp' ? 0 : e.text.length); return }
      if (ev.altKey) return
      const v = vertical(lines, head, ev.key === 'ArrowUp' ? -1 : 1, keepX.current, e.text.length)
      keepX.current = v.x
      go(v.offset)
      return
    }
    keepX.current = undefined
    if ((ev.key === 'Home' || ev.key === 'End') && !ev.ctrlKey && !ev.metaKey) { go(rowEdge(lines, head, ev.key === 'End')); return }
    if (mac && ev.metaKey && (ev.key === 'ArrowLeft' || ev.key === 'ArrowRight')) { go(rowEdge(lines, head, ev.key === 'ArrowRight')); return }
    if (ev.key === 'PageUp' || ev.key === 'PageDown') { go(ev.key === 'PageUp' ? 0 : e.text.length) }
  }

  // toggle makes the selection bold or italic, or plain again, in the
  // block's own family; only offered where the document has that face.
  const toggle = (what: 'bold' | 'italic') => {
    const e = editRef.current
    if (!e) return
    const [a, b] = sel
    if (a === b) return
    const now = styleOf(e.styles, lines, a)
    const want = { ...now, [what]: !now[what] }
    if (!faceFor(e.variants, want)) return
    const styles = e.styles.slice()
    for (let i = a; i < b; i++) styles[i] = { ...styleOf(e.styles, lines, i), [what]: want[what] }
    const next = { ...e, styles }
    setEdit(next)
    void lay(next)
  }

  // regular sets the missing letters the block's regular face has in that
  // face (where a bold or italic subset lacks them), instead of a stand-in.
  const regular = () => {
    const e = editRef.current
    if (!e?.draft?.plain) return
    const next = { ...e, styles: inRegular(e.styles, lines, e.text, e.draft.plain) }
    setEdit(next)
    setNotice(null)
    void lay(next)
  }

  // Shrink to fit: the largest size, at most the block's own, at which
  // the draft no longer runs into what lies below (a few layouts).
  const shrink = async () => {
    const e = editRef.current
    if (!e) return
    const size0 = e.block.lines[0]?.size ?? 10
    let lo = size0 * 0.5
    let hi = size0
    let best: { size: number; draft: Draft } | null = null
    for (let i = 0; i < 7; i++) {
      const mid = (lo + hi) / 2
      const d = await engine.layout(e.text, runs(e.styles), mid).catch((err: Error) => { setNotice(err.message); return null })
      if (!d) return
      if (runsInto(d.ink, e.block.ink, (blocks.get(e.page) ?? []).filter((b) => b.index !== e.block.index)).length === 0) { best = { size: mid, draft: d }; lo = mid } else hi = mid
    }
    // Typed in meanwhile: what was measured is not this text.
    const now = editRef.current
    if (!now || now.block !== e.block || now.text !== e.text || now.styles !== e.styles) return
    if (!best) { setNotice('nofit'); return }
    const sized = { ...e, size: Math.round(best.size * 100) / 100 }
    setEdit({ ...sized, draft: best.draft, laid: layKey({ ...sized, size: best.size }) })
    void lay(sized)
    setNotice(null)
  }

  // Undo and redo inside the block are the field's own (the platform's
  // keys); Workspace's undo takes over once a block is saved.

  // Bold and Italic sit in the workspace's toolbar while a block is open,
  // never over the page's text.
  const toolbar = scroll.closest('.pdf-content')?.querySelector<HTMLElement>('.pdf-tools') ?? null
  // Notes and questions about the block stand in the strip under the
  // toolbar (Workspace's .pdf-te-strip), never over the page: a note at
  // the block covered the text below it.
  const strip = scroll.closest('.pdf-content')?.querySelector<HTMLElement>('.pdf-te-strip') ?? null
  const editPlace = edit ? place(edit.page) : null
  const failPlace = failure ? place(failure.page) : null
  const hoverPlace = hover && (!edit || hover.page !== edit.page || hover.index !== edit.block.index) ? place(hover.page) : null
  const hoverBlock = hover ? blocks.get(hover.page)?.find((b) => b.index === hover.index) : undefined
  const caret = edit && sel[0] === sel[1] ? caretAt(lines, sel[0]) : null
  // The selection's moving end, which the field follows on a touch screen.
  const head = phone && edit ? caretAt(lines, sel[1]) : caret
  const running = edit ? others(edit) : []
  const missing = edit?.draft?.missing && !edit.substitute ? edit.draft.missing : ''
  const plain = missing ? edit?.draft?.plain ?? '' : ''
  // A changed draft the renderer could not draw: the page keeps its own
  // text and the block says so (the text is kept and can be saved).
  const unseen = !!edit && dirty && !!edit.draft && !drawable(edit.draft)
  const said = notice ?? (unseen ? 'This text cannot be shown while editing' : null)
  const sizes = useMemo(() => new Set(edit?.block.lines.map((l) => l.size.toFixed(2))), [edit?.block])
  // Where the caret is, for the field (input methods put their window there).
  const fieldAt = head && editPlace ? { left: editPlace.left + head.at[0] * editPlace.k, top: editPlace.top + (head.at[1] - head.line.ascent) * editPlace.k } : null
  // The box the outline goes around: the block's ink and the draft's.
  const outline = edit ? (edit.draft ? union(edit.block.ink, edit.draft.ink) : edit.block.ink) : null
  // Whether the strip has something to say.
  const noting = !!edit && (!!missing || running.length > 0 || said === 'nofit' || (!!said && said !== 'missing' && said !== 'overlap'))
  // The strip pushes the pages down as it opens and up as it closes; the
  // pages' scroll follows by the same amount, so nothing under the
  // pointer or the caret moves on screen.
  const stripHeight = useRef(0)
  useLayoutEffect(() => {
    const h = strip?.offsetHeight ?? 0
    if (h !== stripHeight.current) {
      scroll.scrollTop += h - stripHeight.current
      stripHeight.current = h
    }
  })

  // The field follows the caret (on a touch screen, inside what the
  // keyboard leaves: spot).
  useLayoutEffect(() => {
    if (!fieldAt || !input.current) return
    if (phone) {
      const lr = layer.current!.getBoundingClientRect()
      spot(lr.left + fieldAt.left, lr.top + fieldAt.top)
      return
    }
    input.current.style.left = `${fieldAt.left}px`
    input.current.style.top = `${fieldAt.top}px`
  })

  // On a touch screen the line being edited stays in view: below the
  // tools and above the bar on the keyboard, as the block opens (and is
  // zoomed to), the keyboard comes or goes, the caret moves and the draft
  // grows a row. Only the pages' own scroll moves, at most once a frame.
  // Nothing else moves it: scrolling, pinching and panning to look
  // elsewhere stay the person's (no listener on the pages' scroll, none
  // on a zoomed view's panning).
  const touchBar = useRef<HTMLDivElement>(null)
  const shown = useRef({ lines, sel })
  shown.current = { lines, sel }
  const frame = useRef(0)
  const showLine = () => {
    if (frame.current) return
    frame.current = requestAnimationFrame(() => {
      frame.current = 0
      const e = editRef.current
      const c = e && !e.saving ? caretAt(shown.current.lines, shown.current.sel[1]) : null
      const pl = e && place(e.page)
      const l = layer.current
      if (!c || !pl || !l) return
      const lr = l.getBoundingClientRect()
      const ys = [c.line.ascent, c.line.descent].map((d) => lr.top + pl.top + (c.at[1] + c.line.up[1] * d) * pl.k)
      const x = lr.left + pl.left + c.at[0] * pl.k
      const sr = scroll.getBoundingClientRect()
      const vv = visualViewport
      const top = Math.max(sr.top, vv?.offsetTop ?? 0) + 12
      const bottom = Math.min(sr.bottom, touchBar.current?.getBoundingClientRect().top ?? Infinity, vv ? vv.offsetTop + vv.height : innerHeight) - 12
      if (Math.max(...ys) > bottom) scroll.scrollTop += Math.max(...ys) - bottom
      else if (Math.min(...ys) < top) scroll.scrollTop -= top - Math.min(...ys)
      if (x > sr.right - 12) scroll.scrollLeft += x - sr.right + 12
      else if (x < sr.left + 12) scroll.scrollLeft -= sr.left + 12 - x
    })
  }
  const showLineNow = useRef(showLine)
  showLineNow.current = showLine
  // The keyboard is up (the bar then needs no room for the home indicator).
  const [keys, setKeys] = useState(false)
  useEffect(() => {
    if (!phone || !open) return
    const vv = visualViewport
    let was = -1
    let tall = -1
    const seen = () => {
      // The workspace fits the window, so the document itself never
      // scrolls; a browser that scrolls it anyway to show the unseen field
      // (Brave on an iPhone, Maintainer, 2026-12-06: the file's name row gone,
      // the bar half under Brave's own bar, the line edited out of sight)
      // is put back first. The bar and the line are then placed in a
      // window that is where it seems. Safari never scrolls it: nothing
      // happens there.
      const doc = document.scrollingElement
      const moved = !!doc && doc.scrollTop !== 0
      if (moved) doc.scrollTop = 0
      const kb = keyboardNow()
      const bar = touchBar.current
      // A bar not yet placed: a new one (the next block's) stands where
      // the stylesheet puts it until placed here.
      const unplaced = !!bar && bar.style.bottom === ''
      // The keyboard's own height, the same however far the person pans
      // the page over it: the line is shown again and the pages' room
      // measured only when it changes (or a bar is new), never as the
      // person pans (a frame at a time, the line was pulled back against
      // the finger: lib/viewport.ts installViewport). The bar alone
      // follows the pan, to stay on the keyboard.
      const h = vv && vv.scale <= 1.01 ? Math.round(innerHeight - vv.height) : 0
      const resized = h !== tall || unplaced
      tall = h
      if (kb === was && !unplaced) {
        if (moved) showLineNow.current()
        return
      }
      was = kb
      // The bar stands on the keyboard as measured (keyboardNow), not on
      // --kb; the workspace measures it again after this (its stage's
      // room, Workspace 'pdf-te-bar').
      if (bar) bar.style.bottom = `${kb}px`
      setKeys(kb > 0)
      if (!resized && !moved) return
      dispatchEvent(new Event('pdf-te-bar'))
      showLineNow.current()
    }
    seen()
    vv?.addEventListener('resize', seen)
    vv?.addEventListener('scroll', seen)
    // (the document's own scroll, which no visual viewport event reports)
    addEventListener('scroll', seen)
    // And looked at again a few times a second while a block is open: a
    // browser does not always say when what is seen changes. In Brave on
    // an iPhone the first block was right and the next ones were not
    // (Maintainer, 2026-12-06, 9:09: the bar half under Brave's bar, the line
    // out of sight): its toolbar settled over the keyboard with no event,
    // after the measure. Only a change acts (moving the bar and showing
    // the line), so a person scrolling away to look is left alone.
    const poll = setInterval(seen, 250)
    const ro = new ResizeObserver(() => showLineNow.current())
    ro.observe(scroll)
    return () => {
      clearInterval(poll)
      vv?.removeEventListener('resize', seen)
      vv?.removeEventListener('scroll', seen)
      removeEventListener('scroll', seen)
      ro.disconnect()
      cancelAnimationFrame(frame.current)
      frame.current = 0
    }
  }, [phone, open, scroll])
  useEffect(() => { if (phone && open) showLine() }, [phone, open, edit?.opened, sel[0], sel[1], edit?.draft])

  // The block's Bold and Italic: in the workspace's toolbar on a computer,
  // in the bar on the keyboard on a touch screen.
  const styleButtons = edit && (
    <>
      {(['bold', 'italic'] as const).map((what) => {
        const now = styleOf(edit.styles, lines, sel[0])
        const label = what === 'bold' ? 'Bold' : 'Italic'
        return (
          <button key={what} type="button" className="pdf-te-tool" aria-label={label} title={label} aria-pressed={now[what]}
            disabled={sel[0] === sel[1] || !faceFor(edit.variants, { ...now, [what]: !now[what] })}
            onPointerDown={(e) => e.preventDefault()} onClick={() => toggle(what)}><Icon name={what} size={18} /></button>
        )
      })}
    </>
  )
  // Cancel puts the block back as it was; Done saves it. Both let the
  // keyboard go.
  const cancel = () => { setEdit(null); setNotice(null); void engine.end(); letGo() }
  const done = () => {
    const since = grabs.current
    void finish().then((ok) => { if (ok) letGo(since) })
  }

  return (
    <div ref={layer} className="pdf-textlayer">
      {hoverPlace && hoverBlock && <Outline place={hoverPlace} box={hoverBlock.ink} kind="hover" />}
      {failure && !edit && failPlace && strip && createPortal(
        <div className="pdf-te-note" role="status">
          <div className="pdf-te-q"><span>{failure.message}</span></div>
        </div>, strip)}
      {edit && editPlace && outline && (
        <>
          <svg className="pdf-te-page" style={{ left: editPlace.left, top: editPlace.top, width: editPlace.width, height: editPlace.height }}
            viewBox={`0 0 ${editPlace.w} ${editPlace.h}`} aria-hidden="true">
            {dirty && edit.draft && drawable(edit.draft) && <Draw edit={edit} place={editPlace} box={outline} />}
            {selectionQuads(lines, sel[0], sel[1]).map((q, i) => <polygon key={i} className="pdf-te-sel" points={q.map((p) => p.join(',')).join(' ')} />)}
            {composing && selectionQuads(lines, composing[0], composing[1]).map((q, i) => <line key={i} className="pdf-te-ime" x1={q[3][0]} y1={q[3][1]} x2={q[2][0]} y2={q[2][1]} style={{ strokeWidth: 1 / editPlace.k }} />)}
            {caret && !edit.saving && <line className="pdf-te-caret" x1={caret.at[0] + caret.line.up[0] * caret.line.descent} y1={caret.at[1] + caret.line.up[1] * caret.line.descent}
              x2={caret.at[0] + caret.line.up[0] * caret.line.ascent} y2={caret.at[1] + caret.line.up[1] * caret.line.ascent} style={{ strokeWidth: 1.5 / editPlace.k }} />}
          </svg>
          <Outline place={editPlace} box={outline} kind="edit" />
          {!edit.saving && pageUpright(edit.page) && edit.block.rotation === 0 && (
            <FrameHandles place={editPlace} block={edit.block} frame={edit.frame} box={outline} onDrag={dragSide} />
          )}
          {!phone && !edit.saving && toolbar && createPortal(
            <div className="pdf-te-bar" role="group" aria-label="Text style">{styleButtons}</div>, toolbar)}
          {strip && noting && createPortal(
            <div className={`pdf-te-note${notice === 'missing' || notice === 'overlap' ? ' urgent' : ''}`} role="status">
              <Notes missing={missing} plain={plain} running={running.length > 0 && !edit.overlap && edit.size === undefined} canShrink={sizes.size === 1}
                notice={said} onSimilar={() => { setEdit({ ...edit, substitute: true }); setNotice(null) }} onRegular={regular}
                onRemove={() => { const t = [...edit.text].filter((c) => !missing.includes(c)).join(''); if (input.current) input.current.value = t; changed(t) }}
                onShrink={() => void shrink()} onKeep={() => { setEdit({ ...edit, overlap: true }); setNotice(null) }} />
              {unseen && <Typed text={edit.text} sel={sel} />}
            </div>, strip)}
        </>
      )}
      {/* The field stands apart from the block's drawing, which waits for
          its page: while the page is drawn again from a new version (the
          block before this one was just saved) the page is not there, and
          a field inside it was taken down with the focus (Maintainer,
          2026-11-29: the first click edited, but typing went nowhere). */}
      {/* On a touch screen the field is always there (and its text set as
          a block opens), so a tap can give it the focus at once. */}
      {(edit || phone) && (
        <textarea ref={input} className="pdf-te-input" aria-label={`Text on page ${edit?.page ?? viewer.currentPageNumber}`} aria-multiline="true" spellCheck={false}
          autoCapitalize="off" autoComplete="off" wrap="off" defaultValue={phone ? '' : edit!.block.text} key={phone ? 'touch' : edit!.opened}
          readOnly={!!edit?.saving} tabIndex={edit ? undefined : -1} data-own-keyboard=""
          onChange={(ev) => changed(ev.target.value)} onKeyDown={onKey}
          onCompositionStart={() => { const t = input.current!; setComposing([t.selectionStart, t.selectionEnd]) }}
          onCompositionUpdate={() => { const t = input.current!; setComposing((c) => (c ? [c[0], t.selectionEnd] : c)) }}
          onCompositionEnd={() => setComposing(null)} />
      )}
      {edit && phone && createPortal(
        <div ref={touchBar} className={`pdf-te-touchbar${keys ? ' keys' : ''}`} role="toolbar" aria-label={`Text on page ${edit.page}`} data-surface="toolbar">
          <button type="button" className="btn btn-ghost" disabled={edit.saving} onPointerDown={(e) => e.preventDefault()} onClick={cancel}><span>Cancel</span></button>
          <span className="pdf-te-touchbar-styles">{styleButtons}</span>
          <button type="button" className="btn btn-primary" disabled={edit.saving} aria-busy={edit.saving} onPointerDown={(e) => e.preventDefault()} onClick={done}><span>Done</span></button>
        </div>, document.body)}
    </div>
  )
}

// foot is an empty layer fixed to the window's foot (.pdf-te-foot),
// made the first time the keyboard is measured.
let foot: HTMLElement | undefined

// keyboardNow is the keyboard's height now, measured up from where a
// layer with bottom: 0 stands rather than from innerHeight, as
// lib/viewport.ts's --kb is. In Safari the two are the same: fixed
// layers stay on the window's foot, behind the keyboard. Where a browser
// lays fixed layers out on the foot of what is seen above the keyboard
// while innerHeight stays the whole window's, --kb counts the keyboard a
// second time: the bar on the keyboard, at bottom: var(--kb), stood that
// far up the screen and the pages above it were squeezed to nothing
// (Brave on an iPhone, Maintainer, 2026-12-06: the bar about 250 px above
// the keyboard; the screenshot's measures fit this, though no iPhone was
// at hand to read them on). The bar is placed from this (TextLayer's
// keyboard watch). (--kb itself stays as it is: the first page has no
// bytes to spare for the layer, web/size-budget.json.)
function keyboardNow(): number {
  const vv = visualViewport
  if (!vv) return 0
  if (!foot?.isConnected) {
    foot = document.createElement('div')
    foot.className = 'pdf-te-foot'
    document.body.append(foot)
  }
  return keyboardInset(foot.getBoundingClientRect().bottom, vv)
}

// viewTop is the user-space y of a view-space y on page n (pdf.js's
// destinations are in user space): a little above the block, so it shows
// with its outline.
function viewTop(viewer: PDFViewer, page: number, y: number): [number] {
  const v = viewer.getPageView(page - 1)?.viewport.clone({ scale: 1 })
  if (!v) return [0]
  const [, uy] = v.convertToPdfPoint(0, Math.max(0, y - 24))
  return [uy]
}

// layKey names what a draft was laid out for.
const layKey = (e: Pick<Editing, 'text' | 'styles' | 'size' | 'frame'>) => JSON.stringify([e.text, runs(e.styles), e.size, e.frame])

// dirtyOf says whether a block's draft differs from what it was.
const dirtyOf = (e: Editing) => e.text !== e.block.text || e.styles.some(Boolean) || e.size !== undefined || (!!e.frame && !e.auto)

const area = (b: Box) => (b[2] - b[0]) * (b[3] - b[1])

// faceFor says whether the page embeds the block's family in a style.
function faceFor(v: Variants, s: { bold: boolean; italic: boolean }) {
  return s.bold ? (s.italic ? v.boldItalic : v.bold) : (s.italic ? v.italic : v.regular)
}

// Outline draws a block's outline outside its ink box: a faint one under
// the pointer, a clear one around the block being edited.
function Outline({ place, box, kind }: { place: Place; box: Box; kind: 'hover' | 'edit' }) {
  const gap = kind === 'edit' ? 4 : 3
  return (
    <div className={`pdf-te-outline ${kind}`} aria-hidden="true" style={{
      left: place.left + box[0] * place.k - gap, top: place.top + box[1] * place.k - gap,
      width: (box[2] - box[0]) * place.k + 2 * gap, height: (box[3] - box[1]) * place.k + 2 * gap,
    }} />
  )
}

// FrameHandles are the two handles on the sides of the box a block is laid
// out in: dragging one makes the box wider or narrower, and the text
// rewraps in it. Marks in 44 px targets, for fingers.
//
// A mark stands on the edit outline and inside its footprint: it reaches
// from 2 px outside the side (clear of the first and last letters, which
// a bar centred on the side half hid) to HANDLE_REACH, a pixel short of
// where the outline's own 4 px of room around the block ends (a block
// sits at a fraction of a pixel, and the bar's edge spills into the next
// one), and is never taller than the outline. Nothing of the editor is then drawn over the page beyond that
// room: an 8 px bar centred 6 px out reached 10 px, over what stood beside
// the block (pdf-book.spec: the screen outside the block stays as it was).
// Screen pixels, so the same at every zoom.
const HANDLE_REACH = 7
const HANDLE_CLEAR = 2
const HANDLE_TALL = 20

// handleSides is where the handles stand, in page units: on the outline
// (the block's ink and its draft's, which is what the person sees as the
// box) until the box is one the editor or the person set (a frame:
// widened to keep a row, or dragged). Then they stand on that box's
// sides, as far from each as the block's ink was from its own box's (a
// letter's overhang or bearing, a pixel or so), so a mark does not jump
// as a drag begins.
function handleSides(block: TextBlock, frame: Frame | undefined, box: Box) {
  if (!frame) return { left: box[0], right: box[2] }
  const sides = frameSides(block, frame)
  return { left: sides.left + block.ink[0] - block.rect[0], right: sides.right + block.ink[2] - block.rect[2] }
}

// frameSides is where a block's box's sides are, in page units: its own,
// or the frame it was widened or dragged to.
function frameSides(block: TextBlock, frame?: Frame | null) {
  const left = block.rect[0] + (frame?.dx ?? 0)
  return { left, right: left + (frame?.width ?? block.rect[2] - block.rect[0]) }
}

function FrameHandles({ place, block, frame, box, onDrag }: {
  place: Place; block: TextBlock; frame?: Frame; box: Box; onDrag: (ev: React.PointerEvent, side: 'left' | 'right') => void
}) {
  const { left, right } = handleSides(block, frame, box)
  const top = place.top + ((box[1] + box[3]) / 2) * place.k - 22
  // The mark's middle, out from its side; its height, the outline's at most
  // (the outline is the block's ink and 4 px around it).
  const out = (HANDLE_CLEAR + HANDLE_REACH) / 2
  const tall = Math.min(HANDLE_TALL, (box[3] - box[1]) * place.k + 8)
  return (
    <>
      {(['left', 'right'] as const).map((side) => (
        <span key={side} className={`pdf-te-handle ${side}`} aria-hidden="true"
          style={{ left: place.left + (side === 'left' ? left : right) * place.k - 22 + (side === 'left' ? -out : out), top, '--mark-w': `${HANDLE_REACH - HANDLE_CLEAR}px`, '--mark-h': `${tall}px` } as React.CSSProperties}
          onPointerDown={(ev) => onDrag(ev, side)} />
      ))}
    </>
  )
}

// Shapes here are styled through their style property, never SVG
// presentation attributes (fill, transform, clip-path, stroke-width):
// WebKit applies the page's style-src policy to those and refuses them.

// Draw draws the draft: the page without the block behind the region the
// block and the draft cover, then the draft's shapes as the PDF renderer
// drew them from the draft's own copy of the file (view space, already
// placed, turned and coloured).
function Draw({ edit, place, box }: { edit: Editing; place: Place; box: Box }) {
  const d = edit.draft!
  const pad = 2
  const clipId = `pdf-te-clip-${edit.page}-${edit.block.index}`
  const [x0, y0, x1, y1] = [box[0] - pad, box[1] - pad, box[2] + pad, box[3] + pad]
  return (
    <g>
      <clipPath id={clipId}><rect x={x0} y={y0} width={x1 - x0} height={y1 - y0} /></clipPath>
      {edit.background
        ? <image href={edit.background} x={0} y={0} width={place.w} height={place.h} style={{ clipPath: `url(#${clipId})` }} preserveAspectRatio="none" />
        : <rect x={x0} y={y0} width={x1 - x0} height={y1 - y0} className="pdf-te-paper" />}
      {d.shapes.map((s, i) => {
        const path = s.d ?? (s.g != null ? d.glyphs[s.g] : undefined)
        if (!path) return null
        const paint = `rgb(${s.fill.slice(0, 3).map((c) => Math.round(c * 255)).join(',')})`
        // Filled (with the shape's own rule), or stroked at its width
        // (outline text); a glyph of the table placed by its matrix.
        const style = {
          ...(s.stroke == null
            ? { fill: paint, fillOpacity: s.fill[3], fillRule: s.evenOdd ? 'evenodd' as const : 'nonzero' as const }
            : { fill: 'none', stroke: paint, strokeOpacity: s.fill[3], strokeWidth: s.stroke }),
          ...(s.d == null ? { transform: `matrix(${s.m.join(',')})` } : {}),
        }
        return <path key={i} className="pdf-te-glyph" d={path} style={style} />
      })}
    </g>
  )
}

// Typed shows the block's text as it is being edited, with the caret or
// the selection, when its draft cannot be drawn on the page: typing and
// deleting were otherwise invisible there (the page keeps its own text),
// and letters could be deleted unseen and saved.
function Typed({ text, sel }: { text: string; sel: [number, number] }) {
  const [a, b] = [Math.min(sel[0], sel[1]), Math.max(sel[0], sel[1])]
  // Characters that draw nothing on the page (a tab, InDesign's "indent
  // to here") are left out here too: the browser would show a box.
  const shown = (t: string) => t.replace(/[\u0000-\u0008\u000b-\u001f\u007f\u00ad\u200b-\u200f\u2060\ufeff]/g, '')
  return (
    <p className="pdf-te-typed" aria-label="Text being edited">
      {shown(text.slice(0, a))}
      {a === b ? <span className="pdf-te-typed-caret" aria-hidden="true" /> : <mark>{shown(text.slice(a, b))}</mark>}
      {shown(text.slice(b))}
    </p>
  )
}

// Notes are the questions asked at the block: letters its fonts lack,
// and a block grown into the text below it.
function Notes({ missing, plain, running, canShrink, notice, onSimilar, onRegular, onRemove, onShrink, onKeep }: {
  missing: string; plain: string; running: boolean; canShrink: boolean; notice: string | null
  onSimilar: () => void; onRegular: () => void; onRemove: () => void; onShrink: () => void; onKeep: () => void
}) {
  return (
    <>
      {missing && (
        <div className="pdf-te-q">
          <span>Not in this font: {[...missing].join(' ')}</span>
          {plain && <button type="button" onPointerDown={(e) => e.preventDefault()} onClick={onRegular}>Use the regular face</button>}
          <button type="button" onPointerDown={(e) => e.preventDefault()} onClick={onSimilar}>Use a similar font</button>
          <button type="button" onPointerDown={(e) => e.preventDefault()} onClick={onRemove}>Remove</button>
        </div>
      )}
      {running && (
        <div className="pdf-te-q">
          <span>Runs into the text below</span>
          {canShrink && <button type="button" onPointerDown={(e) => e.preventDefault()} onClick={onShrink}>Shrink to fit</button>}
          <button type="button" onPointerDown={(e) => e.preventDefault()} onClick={onKeep}>Keep</button>
        </div>
      )}
      {notice === 'nofit' && <div className="pdf-te-q"><span>Too long to fit. Shorten the text or keep it overlapping.</span></div>}
      {notice && !['missing', 'overlap', 'nofit'].includes(notice) && <div className="pdf-te-q"><span>{notice}</span></div>}
    </>
  )
}
