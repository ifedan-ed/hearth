// The Edit mode's pictures and new text (docs/decisions.md, "One Edit
// mode"). In the one Edit mode a click on text edits it in place (the
// text layer, textedit/TextLayer), and a click anywhere else comes here:
// on a picture it selects the picture, with handles to move it and to
// resize it from any corner (mouse, finger or pen); on an empty spot it
// starts new text there, set like the text nearest to it. The selected
// picture's other actions (replace, crop, turn, flip, delete) and Add a
// picture are the Edit panel's (EditPanel), which on a phone is the
// sheet at the foot of the screen.
//
// Every change is one server edit (internal/pdfops: image, add_text,
// add_image), so it joins the workspace's undo and redo like a block
// edit. While a change is saved the selection shows where it goes and
// takes no new drag: the next one has to start from the new version's
// own listing of the picture.
import { useCallback, useEffect, useLayoutEffect, useRef, useState, type KeyboardEvent } from 'react'
import type { PDFViewer } from 'pdfjs-dist/web/pdf_viewer.mjs'
import { pdfApi, type PDFOp, type Picture } from './api'
import type { Shape } from './Overlay'
import { cssFamily, newPicture, pictureAt, placement, same, shownBox, styleNear, wrapWidth, type TextStyle } from './pictures'
import type { Box } from './viewer'
import type { TextBlock } from './textedit/model'

// Selected is the picture the Edit mode has selected: its page, its
// listing in the version `at`, the box it shows in now (moved while it is
// dragged), the part kept while it is being cropped, and whether a change
// to it is being saved.
export type Selected = { page: number; pic: Picture; at: string; box: Box; crop: Box | null; saving: boolean }

// NewText is text being added: its page, its top-left corner (points),
// how it is set and how wide it may run, and what has been typed.
export type NewText = { page: number; point: [number, number]; style: TextStyle; width: number; text: string }

export type EditModeArgs = {
  id: number
  // The open version; on: the Edit mode is the workspace's mode.
  etag: string | undefined
  on: boolean
  viewer: PDFViewer | null
  phone: boolean
  // change runs one server edit as an undo step (Workspace).
  change: (ops: PDFOp[]) => Promise<boolean>
  // The text layer's blocks of a page (for how new text looks).
  blocksOf: { current: ((page: number) => Promise<TextBlock[]>) | null }
  setError: (e: unknown) => void
}

export type EditMode = ReturnType<typeof useEditMode>

export function useEditMode({ id, etag, on, viewer, phone, change, blocksOf, setError }: EditModeArgs) {
  // Each page's pictures, read once per version, when the pointer first
  // comes over the page or it is pressed.
  const listed = useRef<{ at: string | undefined; pages: Map<number, Promise<Picture[]>> }>({ at: undefined, pages: new Map() })
  const picturesOf = useCallback((page: number) => {
    if (listed.current.at !== etag) listed.current = { at: etag, pages: new Map() }
    const pages = listed.current.pages
    let p = pages.get(page)
    if (!p) {
      p = pdfApi.images(id, page).then((r) => r.images)
      pages.set(page, p)
      p.catch(() => pages.delete(page))
    }
    return p
  }, [id, etag])

  const [selected, setSelectedState] = useState<Selected | null>(null)
  // The selection as it is now, for code that resumes after waiting (a
  // render's own value may be older by then).
  const selRef = useRef<Selected | null>(null)
  const setSelected = (v: Selected | null | ((s: Selected | null) => Selected | null)) => {
    const next = typeof v === 'function' ? v(selRef.current) : v
    selRef.current = next
    setSelectedState(next)
  }
  const [hover, setHover] = useState<{ page: number; pic: Picture } | null>(null)
  const [newText, setNewText] = useState<NewText | null>(null)
  // A picture just added: selected once the new version lists it.
  const adding = useRef<{ page: number; before: Picture[] } | null>(null)
  const newTextRef = useRef<NewText | null>(null)
  newTextRef.current = newText

  // The displayed size of a page, in points.
  const sizeOf = (page: number) => {
    const v = viewer?.getPageView(page - 1)?.viewport.clone({ scale: 1 })
    return v ? { w: v.width, h: v.height } : { w: 1, h: 1 }
  }

  // clear lets go of everything (the mode ends, an undo).
  const clear = useCallback(() => { setSelected(null); setHover(null); setNewText(null); adding.current = null }, [])
  useEffect(() => { if (!on) { moveNow(); clear() } }, [on])

  // A new version: the selected picture is read again from it (the same
  // number: moving, turning, cropping or replacing keep a picture's place
  // in the page's drawing order), and a picture just added is found.
  useEffect(() => {
    if (!etag) return
    const add = adding.current
    if (add) {
      adding.current = null
      void picturesOf(add.page).then((list) => {
        const p = newPicture(add.before, list)
        setSelected(p ? { page: add.page, pic: p, at: etag, box: shownBox(p), crop: null, saving: false } : null)
      }, setError)
      return
    }
    const sel = selRef.current
    if (!sel || sel.at === etag) return
    void picturesOf(sel.page).then((list) => {
      // Only if nothing else was selected meanwhile.
      if (selRef.current !== sel) return
      const p = list[sel.pic.image - 1]
      setSelected(p ? { page: sel.page, pic: p, at: etag, box: shownBox(p), crop: null, saving: false } : null)
    }, () => { if (selRef.current === sel) setSelected(null) })
  }, [etag])

  // run saves one change to the selected picture; the selection waits
  // for the new version (above), or comes back as it was when nothing
  // was saved.
  const run = async (op: Partial<PDFOp>, after?: Partial<Selected>) => {
    const sel = selected
    if (!sel || sel.saving) return
    setSelected({ ...sel, ...after, saving: true })
    // A picture Hearth cropped is shown whole again before it is replaced:
    // the new picture fills the old one's box, and the old crop would cut it.
    const first: PDFOp[] = op.action === 'replace' && sel.pic.has_editor_crop ? [{ op: 'image', page: sel.page, image: sel.pic.image, action: 'remove_crop' } as PDFOp] : []
    const ok = await change([...first, { op: 'image', page: sel.page, image: sel.pic.image, ...op } as PDFOp])
    if (!ok) setSelected({ ...sel, saving: false, box: shownBox(sel.pic), crop: null })
  }

  // The selection's own changes.
  const moveTo = () => {
    const sel = selected
    if (!sel || same(sel.box, shownBox(sel.pic))) return
    void run({ action: 'move', rect: placement(sel.pic.rect, shownBox(sel.pic), sel.box) })
  }
  const actions = {
    replace: (file: number) => run({ action: 'replace', file }),
    turn: () => run({ action: 'rotate_by', degrees: 90 }),
    flip: () => run({ action: 'flip_horizontal' }),
    remove: async () => {
      const sel = selected
      if (!sel || sel.saving) return
      // Let go first: the new version's picture with this number is
      // another one (the next in drawing order).
      setSelected(null)
      if (!(await change([{ op: 'image', page: sel.page, image: sel.pic.image, action: 'delete' } as PDFOp]))) setSelected(sel)
    },
    startCrop: () => setSelected((s) => (s && !s.saving ? { ...s, crop: s.box } : s)),
    cancelCrop: () => setSelected((s) => (s ? { ...s, crop: null } : s)),
    applyCrop: () => {
      const sel = selected
      if (!sel?.crop) return
      if (same(sel.crop, sel.box)) { setSelected({ ...sel, crop: null }); return }
      void run({ action: 'crop', rect: sel.crop }, { box: sel.crop })
    },
    removeCrop: () => run({ action: 'remove_crop' }),
    deselect: () => { moveNow(); setSelected(null) },
    // addPicture places a file's picture on page, in its own shape,
    // centred (the server sizes it), and selects it once it is there.
    addPicture: async (page: number, file: number) => {
      setSelected(null)
      const before = await picturesOf(page).catch(() => [] as Picture[])
      adding.current = { page, before }
      if (!(await change([{ op: 'add_image', page, file } as PDFOp]))) adding.current = null
    },
  }

  // commitText saves the new text (nothing, if none was typed).
  // Blur and a tool change may ask for the same text. Share the
  // result and put the draft back if the change was refused.
  const writing = useRef<Promise<boolean> | null>(null)
  const commitText = (): Promise<boolean> => {
    if (writing.current) return writing.current
    const t = newTextRef.current
    newTextRef.current = null
    setNewText(null)
    if (!t || !t.text.trim()) return Promise.resolve(true)
    const s = t.style
    writing.current = change([{ op: 'add_text', page: t.page, point: t.point, text: t.text, size: s.size, font: s.font, bold: s.bold || undefined,
      italic: s.italic || undefined, color: s.color, width: Math.round(t.width) } as PDFOp]).then((ok) => {
      if (!ok) setNewText((current) => current ?? t)
      return ok
    }).finally(() => { writing.current = null })
    return writing.current
  }

  // miss takes the pointer over no text block: a hover outlines the
  // picture under it; a press puts away what was selected or being typed
  // (and does nothing more, as a click away does), else selects the
  // picture there, else starts new text.
  const miss = async (at: { page: number; p: [number, number] } | null, press: boolean) => {
    if (!on) return
    if (!press) {
      if (!at) { setHover(null); return }
      const list = await picturesOf(at.page).catch(() => [] as Picture[])
      const p = pictureAt(list, at.p, sizeOf(at.page))
      setHover((h) => (p ? (h?.page === at.page && h.pic.image === p.image ? h : { page: at.page, pic: p }) : null))
      return
    }
    if (!at) return
    if (newTextRef.current) { await commitText(); return }
    const list = await picturesOf(at.page).catch((e) => { setError(e); return [] as Picture[] })
    const p = pictureAt(list, at.p, sizeOf(at.page))
    const sel = selRef.current
    if (p && etag) {
      if (sel?.saving) return
      moveNow()
      setSelected({ page: at.page, pic: p, at: etag, box: shownBox(p), crop: null, saving: false })
      setHover(null)
      return
    }
    if (sel) { if (!sel.saving) { moveNow(); setSelected(null) } return }
    const blocks = (await blocksOf.current?.(at.page).catch(() => [] as TextBlock[])) ?? []
    const style = styleNear(blocks, at.p)
    const { w } = sizeOf(at.page)
    // The click is where the first row's middle goes.
    const point: [number, number] = [at.p[0], Math.max(0, at.p[1] - style.size * 0.6)]
    setNewText({ page: at.page, point, style, width: wrapWidth(point[0], w, blocks), text: '' })
  }

  // editing hears the text layer: a block opened puts away the rest.
  const editing = (open: boolean) => {
    if (!open) return
    void commitText()
    moveNow()
    setSelected(null)
    setHover(null)
  }

  // Keys on the selected picture: arrows move it a point (ten with
  // Shift), saved once the keys rest; Delete removes it; Escape lets go.
  const nudge = useRef<ReturnType<typeof setTimeout> | null>(null)
  // moveNow saves a move by keys that still waits, for a picture let go.
  const moveNow = () => {
    const sel = selRef.current
    if (!nudge.current || !sel || sel.saving) return
    clearTimeout(nudge.current)
    nudge.current = null
    if (!same(sel.box, shownBox(sel.pic))) void change([{ op: 'image', page: sel.page, image: sel.pic.image, action: 'move', rect: placement(sel.pic.rect, shownBox(sel.pic), sel.box) } as PDFOp])
  }
  const onKey = (e: KeyboardEvent) => {
    const sel = selected
    if (!sel || sel.saving) return
    if (e.key === 'Escape') { e.preventDefault(); if (sel.crop) actions.cancelCrop(); else { moveNow(); setSelected(null) } return }
    if ((e.key === 'Delete' || e.key === 'Backspace') && !sel.crop) { e.preventDefault(); void actions.remove(); return }
    const step = e.shiftKey ? 10 : 1
    const d = ({ ArrowLeft: [-step, 0], ArrowRight: [step, 0], ArrowUp: [0, -step], ArrowDown: [0, step] } as Record<string, number[]>)[e.key]
    if (!d || sel.crop) return
    e.preventDefault()
    const box: Box = [sel.box[0] + d[0], sel.box[1] + d[1], sel.box[2] + d[0], sel.box[3] + d[1]]
    setSelected({ ...sel, box })
    if (nudge.current) clearTimeout(nudge.current)
    nudge.current = setTimeout(() => { nudge.current = null; setCommit((n) => n + 1) }, 600)
  }
  // A move made by keys is saved from the selection as it then is.
  const [commit, setCommit] = useState(0)
  useEffect(() => { if (commit) moveTo() }, [commit])
  useEffect(() => () => { if (nudge.current) clearTimeout(nudge.current) }, [])

  // The selected picture is kept in view with its handles (a move can
  // take them under a phone's sheet), and takes the keyboard on a
  // computer.
  const selKey = selected && !selected.saving ? `${selected.page}:${selected.pic.image}:${selected.at}` : ''
  useLayoutEffect(() => {
    if (!selKey) return
    // The page of a new version may still be being drawn (its shapes
    // come with it): try again on the next frames, for a second at most.
    let frame = 0
    let tries = 0
    const take = () => {
      const el = document.querySelector<HTMLElement>('.pdf-shape.picture.movable')
      if (!el) {
        if (tries++ < 60) frame = requestAnimationFrame(take)
        return
      }
      reveal(el)
      if (phone) return
      el.focus({ preventScroll: true })
      // Again after the frame: a dialog that just closed (the file picker
      // of Add a picture or Replace) hands the focus back to its button.
      frame = requestAnimationFrame(() => { if (el.isConnected) el.focus({ preventScroll: true }) })
    }
    take()
    return () => cancelAnimationFrame(frame)
  }, [selKey])

  // The shapes over the pages.
  const shapes: Shape[] = []
  if (on && hover && !(selected?.page === hover.page && selected.pic.image === hover.pic.image)) {
    shapes.push({ key: 'pic-hover', page: hover.page, box: shownBox(hover.pic), kind: 'hover' })
  }
  if (on && selected) {
    const sel = selected
    const label = `Picture ${sel.pic.image}`
    const moved = !same(sel.box, shownBox(sel.pic))
    const ghost = moved && viewer ? <Ghost viewer={viewer} page={sel.page} box={shownBox(sel.pic)} /> : null
    if (sel.saving) {
      shapes.push({ key: 'pic-sel', page: sel.page, box: sel.box, kind: 'picture', label, children: ghost ?? undefined })
    } else if (sel.crop) {
      // The whole picture, the part that will be cut off dimmed.
      const [w, h] = [sel.box[2] - sel.box[0], sel.box[3] - sel.box[1]]
      const pc = (v: number) => `${(v * 100).toFixed(3)}%`
      shapes.push({
        key: 'pic-whole', page: sel.page, box: sel.box, kind: 'cropping',
        children: <div className="pdf-crop-keep" style={{ left: pc((sel.crop[0] - sel.box[0]) / w), top: pc((sel.crop[1] - sel.box[1]) / h),
          width: pc((sel.crop[2] - sel.crop[0]) / w), height: pc((sel.crop[3] - sel.crop[1]) / h) }} />,
      })
      shapes.push({
        key: 'pic-crop', page: sel.page, box: sel.crop, kind: 'picture', label: `Part of picture ${sel.pic.image} to keep`,
        corners: { keep: false, within: sel.box }, onKey,
        onMove: (b) => setSelected((s) => (s?.crop ? { ...s, crop: inside(b, s.box) } : s)),
      })
    } else {
      shapes.push({
        key: 'pic-sel', page: sel.page, box: sel.box, kind: 'picture', label, corners: { keep: true }, onKey, children: ghost, focus: !phone,
        onMove: (b) => setSelected((s) => (s && !s.saving ? { ...s, box: b } : s)), onDone: () => setCommit((n) => n + 1),
      })
    }
  }
  if (on && newText && phone) {
    // On a phone the text is typed in the sheet; the page shows where it goes.
    shapes.push({ key: 'newtext', page: newText.page, kind: 'newtext',
      box: [newText.point[0], newText.point[1], newText.point[0] + newText.width, newText.point[1] + newText.style.size * 1.25] })
  }
  if (on && newText && !phone && viewer) {
    shapes.push({
      key: 'newtext', page: newText.page, kind: 'newtext', label: 'New text',
      box: [newText.point[0], newText.point[1], newText.point[0] + newText.width, newText.point[1] + newText.style.size * 1.25],
      children: <NewTextField viewer={viewer} t={newText} onChange={(text) => setNewText((n) => (n ? { ...n, text } : n))}
        onDone={() => void commitText()} onCancel={() => setNewText(null)} />,
    })
  }

  return { shapes, miss, editing, selected, newText, setNewText, commitText, actions, clear, phone, hovering: !!hover }
}

// inside moves a dragged crop box back inside the picture's box (its
// corners are bounded already; its body may be dragged off).
function inside(b: Box, within: Box): Box {
  const w = Math.min(b[2] - b[0], within[2] - within[0]), h = Math.min(b[3] - b[1], within[3] - within[1])
  const x = Math.min(Math.max(b[0], within[0]), within[2] - w), y = Math.min(Math.max(b[1], within[1]), within[3] - h)
  return [x, y, x + w, y + h]
}

// Ghost shows the picture where it is being dragged: its pixels copied
// once from the page as pdf.js drew it, stretched to the box as it
// changes. (The page keeps its own drawing until the change is saved.)
function Ghost({ viewer, page, box }: { viewer: PDFViewer; page: number; box: Box }) {
  const ref = useRef<HTMLCanvasElement>(null)
  useLayoutEffect(() => {
    const out = ref.current
    const view = viewer.getPageView(page - 1)
    const src = view?.div?.querySelector('canvas') as HTMLCanvasElement | null
    if (!out || !src || !view) return
    // Canvas pixels per point.
    const k = src.width / view.viewport.clone({ scale: 1 }).width
    const [sx, sy, sw, sh] = [box[0] * k, box[1] * k, (box[2] - box[0]) * k, (box[3] - box[1]) * k]
    out.width = Math.max(1, Math.round(sw))
    out.height = Math.max(1, Math.round(sh))
    out.getContext('2d')?.drawImage(src, sx, sy, sw, sh, 0, 0, out.width, out.height)
  }, [])
  return <canvas ref={ref} className="pdf-ghost" aria-hidden="true" />
}

// NewTextField is where new text is typed on a computer: at the place
// clicked, in the size, family and colour it will have, wrapping where it
// will. Enter starts a new line; Escape, or a click elsewhere, adds it
// (an empty field adds nothing).
function NewTextField({ viewer, t, onChange, onDone, onCancel }: {
  viewer: PDFViewer; t: NewText; onChange: (text: string) => void; onDone: () => void; onCancel: () => void
}) {
  const ref = useRef<HTMLTextAreaElement>(null)
  const view = viewer.getPageView(t.page - 1)
  const k = view ? (view.div as HTMLElement).clientWidth / view.viewport.clone({ scale: 1 }).width : 1
  useLayoutEffect(() => { ref.current?.focus({ preventScroll: true }) }, [])
  // The field grows with its rows.
  useLayoutEffect(() => {
    const f = ref.current
    if (!f) return
    f.style.height = 'auto'
    f.style.height = `${f.scrollHeight}px`
  })
  return (
    <textarea ref={ref} className="pdf-newtext" aria-label="New text" value={t.text} rows={1} spellCheck
      style={{ fontFamily: cssFamily[t.style.font], fontSize: t.style.size * k, fontWeight: t.style.bold ? 700 : 400,
        fontStyle: t.style.italic ? 'italic' : 'normal', color: t.style.color }}
      onChange={(e) => onChange(e.target.value)}
      onBlur={(e) => {
        // A navigation question must not commit the draft before Cancel.
        if (t.text.trim() && !e.relatedTarget?.closest('.pdf-bar, .pdf-tools') && !document.querySelector('dialog[open]')) onDone()
      }}
      onPointerDown={(e) => e.stopPropagation()}
      onKeyDown={(e) => {
        if (e.key === 'Escape') { e.preventDefault(); if (t.text.trim()) onDone(); else onCancel() }
        else if (e.key === 'Enter' && (e.ctrlKey || e.metaKey)) { e.preventDefault(); onDone() }
      }} />
  )
}

// reveal scrolls the pages so a selected shape shows whole with its
// handles (28 px around it), as little as it takes: done by hand, as
// Safari's scrollIntoView left it under the phone's sheet.
export function reveal(el: HTMLElement) {
  const scroller = el.closest<HTMLElement>('.pdf-scroll')
  if (!scroller) return
  const r = el.getBoundingClientRect(), v = scroller.getBoundingClientRect()
  const pad = 28
  if (r.bottom + pad > v.bottom) scroller.scrollTop += Math.min(r.bottom + pad - v.bottom, r.top - pad - v.top)
  else if (r.top - pad < v.top) scroller.scrollTop -= v.top - (r.top - pad)
}
