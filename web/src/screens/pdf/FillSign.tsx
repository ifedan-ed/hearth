// Fill & Sign: the bar that says what a PDF asks for ("This document has
// 3 fields to fill and 1 place to sign") and the guide that leads through
// it. Loaded only when the analysis found something to do (or a scan
// whose text is not recognised yet), so an ordinary
// PDF never fetches this code.
//
// Fields are filled in pdf.js's own form widgets (each focused in turn,
// so a phone's keyboard opens on it); places on the page (a signature,
// initials, a date, a name, text) are chosen here and shown over the page
// until Done, which saves the form values (pdf.js) and then places
// everything else in one change on the server (internal/pdfops add_image
// and add_text, an incremental update: the page keeps its structure).
// Every place is a suggestion: it can be moved, resized or skipped.
// Marks (a tick, a cross, a dot: marks.ts) go anywhere on a page the
// same way, for a box the form prints without a field.
import { useEffect, useMemo, useRef, useState } from 'react'
import { currentBoot } from '../../lib/boot'
import { Icon } from '../../ui/icons'
import { Button, Dialog, ErrorText, IconButton, Loading } from '../../ui/ui'
import { useData } from '../../lib/data'
import { Maker } from '../signing/Maker'
import { base64Of, markURL, sapi } from '../signing/sapi'
import type { PDFOp } from './api'
import { steps as order, summary, today, type Needs, type Step } from './needs'
import { closeOcr, ocrClosed } from './ocrClosed'
import type { Shape } from './Overlay'
import { clearOf, markAt, markKinds, markPicture, type Mark, type MarkKind } from './marks'
import { scaleOf, visibleCentre, type Box, type Surface } from './viewer'

type Props = {
  // fileId: the PDF's file, under which the Recognise text bar's × is
  // remembered (ocrClosed.ts).
  fileId: number
  needs: Needs
  surface: Surface
  canEdit: boolean
  // dirty: pdf.js holds form values not saved yet.
  dirty: boolean
  save: () => Promise<void>
  edit: (ops: PDFOp[]) => Promise<boolean>
  setShapes: (s: Shape[]) => void
  onDone: () => void
  // ocr queues Recognise text (null: the person cannot have it run): a
  // scan without text has no places until it has run (needs.unread).
  ocr: { recognising: boolean; run: () => Promise<void> } | null
}

// me is the person signed in (the bar's × is remembered per person).
const me = () => currentBoot()?.user?.id ?? 0

// Placed is what a place will get on Done: the change and its preview.
type Placed = { op: PDFOp; preview: { text?: string; image?: string } }

export default function FillSign({ fileId, needs, surface, canEdit, dirty, save, edit, setShapes, onDone, ocr }: Props) {
  const [active, setActive] = useState(false)
  const [closed, setClosed] = useState(false)
  const [skipped, setSkipped] = useState<Set<string>>(new Set())
  const [boxes, setBoxes] = useState<Record<string, Box>>({})
  const [placed, setPlaced] = useState<Record<string, Placed>>({})
  const [at, setAt] = useState(0)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<unknown>(null)
  const [choosing, setChoosing] = useState<Step | null>(null)
  // The marks put on the pages, and the one picked (moved, removed).
  const [marks, setMarks] = useState<Mark[]>([])
  const [picked, setPicked] = useState<string | null>(null)
  const pictures = useRef<Partial<Record<MarkKind, string>>>({})
  const pictureOf = (k: MarkKind) => (pictures.current[k] ??= markPicture(k))
  const all = useMemo(() => order(needs).filter((s) => !skipped.has(s.key)), [needs, skipped])
  const cur = all[Math.min(at, all.length - 1)]
  const boxOf = (s: Step): Box => boxes[s.key] ?? (s.box as Box)
  const text = summary(needs.counts)
  const bottom = useKeyboardGap()

  // The places over the pages: each place (the current one movable), and
  // what was put in each.
  useEffect(() => {
    if (!active) { setShapes([]); return }
    const markShapes: Shape[] = marks.map((m) => {
      const here = m.key === picked
      return {
        key: 'fm:' + m.key, page: m.page, box: m.box, kind: 'placed', label: markKinds.find((k) => k.kind === m.kind)!.name,
        onClick: () => setPicked(m.key),
        onMove: here ? (b: Box) => setMarks((cur) => cur.map((x) => (x.key === m.key ? { ...x, box: b } : x))) : undefined,
        onKey: here ? (e) => { if (e.key === 'Delete' || e.key === 'Backspace') { e.preventDefault(); removeMark(m.key) } } : undefined,
        focus: here,
        children: <img src={pictureOf(m.kind)} alt="" />,
      }
    })
    setShapes([...markShapes, ...all.filter((s) => s.kind === 'place').map((s): Shape => {
      const p = placed[s.key]
      const here = s === cur
      return {
        key: 'fs:' + s.key, page: s.page, box: boxOf(s), kind: p ? 'placed' : 'place', label: s.kind === 'place' ? placeWords[s.place] : '',
        onClick: () => setAt(all.indexOf(s)),
        onMove: here ? (b: Box) => setBoxes((cur) => ({ ...cur, [s.key]: b })) : undefined,
        children: p ? (p.preview.image ? <img src={p.preview.image} alt="" /> : <span>{p.preview.text}</span>) : here ? <span className="pdf-place-label">{placeWords[s.kind === 'place' ? s.place : 'text']}</span> : null,
      }
    })])
  }, [active, all, cur, placed, boxes, marks, picked])

  // addMark puts a mark in the middle of what is in view, picked so it
  // can be dragged to its box at once.
  const addMark = (kind: MarkKind) => {
    const c = visibleCentre(surface.viewer)
    const view = c && surface.viewer.getPageView(c.page - 1)
    if (!c || !view) return
    const one = view.viewport.clone({ scale: 1 })
    const key = `${kind}-${Date.now()}-${marks.length}`
    setMarks([...marks, { key, kind, page: c.page, box: clearOf(markAt(c.x, c.y, one.width, one.height), c.page, marks, one.width, 48 / scaleOf(surface.viewer, c.page)) }])
    setPicked(key)
  }
  const removeMark = (key: string) => {
    setMarks((cur) => cur.filter((m) => m.key !== key))
    setPicked(null)
  }
  useEffect(() => () => setShapes([]), [])

  // Moving to a step: its page scrolled so the place sits in the upper
  // third, and a field's widget focused.
  useEffect(() => {
    if (!active || !cur) return
    const view = surface.viewer.getPageView(cur.page - 1)
    const scroller = surface.viewer.container as HTMLElement
    const show = () => {
      const div = view?.div as HTMLElement | undefined
      if (!div) return
      const k = scaleOf(surface.viewer, cur.page)
      const b = boxOf(cur)
      scroller.scrollTo({ top: div.offsetTop + b[1] * k - scroller.clientHeight / 3, behavior: 'smooth' })
      if (cur.kind === 'field') focusWidget(div, b, k)
    }
    if (!view?.div?.isConnected) surface.viewer.currentPageNumber = cur.page
    // pdf.js draws the page (and its form layer) as it comes into view.
    const t = setTimeout(show, 120)
    const t2 = setTimeout(() => cur.kind === 'field' && show(), 700)
    return () => { clearTimeout(t); clearTimeout(t2) }
  }, [active, cur?.key])

  const finish = async () => {
    setBusy(true)
    setError(null)
    try {
      if (dirty) await save()
      const ops = Object.entries(placed).map(([key, p]) => {
        const s = all.find((x) => x.key === key)
        return s ? fitOp(p.op, boxOf(s)) : p.op
      })
      for (const m of marks) ops.push({ op: 'add_image', page: m.page, rect: [...m.box], png: base64Of(pictureOf(m.kind)) })
      if (ops.length && !(await edit(ops))) return
      setActive(false)
      setPlaced({})
      setMarks([])
      setPicked(null)
      onDone()
    } catch (e) {
      setError(e)
    } finally {
      setBusy(false)
    }
  }

  if (closed) return null
  if (!text) {
    // A scan not recognised yet: nothing found, and why, with the way
    // to find it (AGENTS.md, "Screen text": a label and the control).
    // Closed once for this document, it stays closed (Tools still has
    // Recognise text).
    if (!needs.unread?.length || !ocr || ocrClosed(me(), fileId)) return null
    return (
      <div className="pdf-needs" role="status">
        <Icon name="ocr" size={20} />
        <span>Places to sign can be found once text is recognised</span>
        <Button kind="primary" busy={ocr.recognising} disabled={ocr.recognising} onClick={() => void ocr.run()}>
          {ocr.recognising ? 'Recognising…' : 'Recognise text'}
        </Button>
        <IconButton icon="x" label="Close" onClick={() => { closeOcr(me(), fileId); setClosed(true) }} />
      </div>
    )
  }
  if (!active) {
    return (
      <div className="pdf-needs" role="status">
        <Icon name="signature" size={20} />
        <span>{text}</span>
        {canEdit && <Button kind="primary" onClick={() => { setActive(true); setAt(0) }}>Fill & Sign</Button>}
        <IconButton icon="x" label="Close" onClick={() => setClosed(true)} />
      </div>
    )
  }
  const n = all.length
  return (
    <>
      <div className="pdf-guide" role="toolbar" aria-label="Fill & Sign" style={{ bottom }}>
        <Button icon="chevronUp" disabled={at === 0} onClick={() => setAt(at - 1)} aria-label="Previous">Previous</Button>
        <span className="pdf-guide-what">
          {cur ? <>{at + 1} of {n} · {cur.kind === 'field' ? fieldWords(cur) : placeWords[cur.place]}{cur.required && <span className="pdf-req" title="Required"> *</span>}</> : 'Nothing left'}
        </span>
        {cur?.kind === 'place' && (
          <>
            <Button kind="primary" onClick={() => setChoosing(cur)}>{placed[cur.key] ? 'Change' : placeAction[cur.place]}</Button>
            <IconButton icon="trash" label="Skip this place" onClick={() => {
              setSkipped(new Set([...skipped, cur.key]))
              const next = { ...placed }
              delete next[cur.key]
              setPlaced(next)
            }} />
          </>
        )}
        <Button icon="chevronDown" disabled={at >= n - 1} onClick={() => setAt(at + 1)} aria-label="Next">Next</Button>
        <span className="pdf-guide-marks" role="group" aria-label="Marks">
          {markKinds.map((k) => <IconButton key={k.kind} icon={k.icon} label={k.label} onClick={() => addMark(k.kind)} />)}
          {picked && <IconButton icon="trash" label="Remove mark" onClick={() => removeMark(picked)} />}
        </span>
        <Button kind="primary" busy={busy} onClick={() => void finish()}>Done</Button>
        <IconButton icon="x" label="Leave Fill & Sign" onClick={() => setActive(false)} />
      </div>
      <ErrorText error={error} />
      {choosing && choosing.kind === 'place' && (
        <PlaceDialog step={choosing} box={boxOf(choosing)} onClose={() => setChoosing(null)} onPlace={(p) => {
          setPlaced({ ...placed, [choosing.key]: p })
          setChoosing(null)
          if (at < n - 1) setAt(at + 1)
        }} />
      )}
    </>
  )
}

const placeWords = { signature: 'Signature', initials: 'Initials', date: 'Date', name: 'Name', text: 'Text' } as const
const placeAction = { signature: 'Sign', initials: 'Initial', date: 'Date', name: 'Name', text: 'Write' } as const

function fieldWords(s: Extract<Step, { kind: 'field' }>) {
  const t = s.field.type
  return t === 'checkbox' ? 'Tick box' : t === 'radio' ? 'Choice' : t === 'combo' || t === 'list' ? 'Choose' : 'Field'
}

// fitOp moves a change to where its place ended up (moved or resized).
function fitOp(op: PDFOp, b: Box): PDFOp {
  if (op.op === 'add_image') return { ...op, rect: [...b] }
  const size = textSize(b, op.text ?? '')
  return { ...op, point: [b[0] + 2, b[3] - size - 2], size }
}

// textSize fits a line of text inside a place: no taller than most of its
// height, no wider than its width (a character is taken as 0.55 of the
// size, a little over Helvetica's average), so the text never spills
// onto the page around the place.
const textSize = (b: Box, text: string) => Math.max(4, Math.min(11, (b[3] - b[1]) * 0.7, (b[2] - b[0] - 4) / (0.55 * Math.max(1, text.length))))

// PlaceDialog chooses what goes in a place: a saved signature or initials
// (or one drawn now), or a line of text (today's date, the person's
// name).
function PlaceDialog({ step, box, onClose, onPlace }: { step: Extract<Step, { kind: 'place' }>; box: Box; onClose: () => void; onPlace: (p: Placed) => void }) {
  const picture = step.place === 'signature' || step.place === 'initials'
  return (
    <Dialog open title={placeWords[step.place]} onClose={onClose}>
      {picture ? <PictureChoice role={step.place === 'initials' ? 'initials' : 'signature'} onPick={async (png, url) => {
        onPlace({ op: { op: 'add_image', page: step.page, rect: [...box], png }, preview: { image: url } })
      }} /> : <TextChoice initial={step.place === 'date' ? today() : step.place === 'name' ? currentBoot()?.user?.displayName ?? '' : ''} onPick={(text) => {
        const size = textSize(box, text)
        onPlace({ op: { op: 'add_text', page: step.page, point: [box[0] + 2, box[3] - size - 2], text, size }, preview: { text } })
      }} />}
    </Dialog>
  )
}

function TextChoice({ initial, onPick }: { initial: string; onPick: (t: string) => void }) {
  const [text, setText] = useState(initial)
  return (
    <form className="stack" onSubmit={(e) => { e.preventDefault(); if (text.trim()) onPick(text.trim()) }}>
      <input className="pdf-input" aria-label="Text" dir="auto" value={text} onChange={(e) => setText(e.target.value)} autoFocus />
      <div className="actions"><Button kind="primary" type="submit" disabled={!text.trim()}>Place</Button></div>
    </form>
  )
}

// PictureChoice offers the person's saved signatures (or initials), the
// default first, and drawing a new one (kept in My signatures too).
function PictureChoice({ role, onPick }: { role: 'signature' | 'initials'; onPick: (png: string, url: string) => Promise<void> }) {
  const marks = useData(() => sapi.marks())
  const [drawing, setDrawing] = useState(false)
  const [error, setError] = useState<unknown>(null)
  const mine = (marks.data ?? []).filter((m) => m.role === role).sort((a, b) => Number(b.default) - Number(a.default))
  const pick = async (id: number) => {
    try {
      const r = await fetch(markURL(id), { credentials: 'include' })
      const blob = await r.blob()
      await onPick(base64Of(await dataURL(blob)), URL.createObjectURL(blob))
    } catch (e) {
      setError(e)
    }
  }
  if (!marks.data && !marks.error) return <Loading />
  if (drawing || !mine.length) {
    return <Maker initials={role === 'initials'} onMade={async (m) => {
      try {
        await sapi.addMark(role, m.source, base64Of(m.png))
        await onPick(base64Of(m.png), m.png)
      } catch (e) {
        setError(e)
      }
    }} />
  }
  return (
    <div className="stack">
      <div className="pdf-marks">
        {mine.map((m) => (
          <button key={m.id} type="button" className="pdf-mark" aria-label={m.default ? `Use my ${role}` : `Use this ${role}`} onClick={() => void pick(m.id)}>
            <img src={markURL(m.id)} alt="" />
          </button>
        ))}
      </div>
      <Button icon="ink" onClick={() => setDrawing(true)}>Draw another</Button>
      <ErrorText error={error} />
    </div>
  )
}

const dataURL = (b: Blob) => new Promise<string>((ok, fail) => {
  const r = new FileReader()
  r.onload = () => ok(String(r.result))
  r.onerror = () => fail(r.error)
  r.readAsDataURL(b)
})

// focusWidget focuses pdf.js's form widget over a field's box: the one in
// the page's form layer whose box is closest (pdf.js gives its widgets no
// field names to find them by).
function focusWidget(page: HTMLElement, b: Box, k: number) {
  const base = page.getBoundingClientRect()
  const cx = base.left + ((b[0] + b[2]) / 2) * k, cy = base.top + ((b[1] + b[3]) / 2) * k
  let best: HTMLElement | null = null, d = Infinity
  page.querySelectorAll<HTMLElement>('.annotationLayer input, .annotationLayer select, .annotationLayer textarea').forEach((el) => {
    const r = el.getBoundingClientRect()
    const dd = Math.hypot(r.left + r.width / 2 - cx, r.top + r.height / 2 - cy)
    if (dd < d) { d = dd; best = el }
  })
  const el = best as HTMLElement | null
  if (el && d < 40) {
    el.focus({ preventScroll: true })
    el.classList.add('pdf-current')
    setTimeout(() => el.classList.remove('pdf-current'), 1500)
  }
}

// useKeyboardGap is how far the on-screen keyboard reaches up from the
// bottom of the window (0 without one), so the guide sits above it.
function useKeyboardGap(): number {
  const [gap, setGap] = useState(0)
  const ref = useRef(0)
  useEffect(() => {
    const vv = window.visualViewport
    if (!vv) return
    const on = () => {
      const g = Math.max(0, Math.round(innerHeight - vv.height - vv.offsetTop))
      if (g !== ref.current) { ref.current = g; setGap(g) }
    }
    vv.addEventListener('resize', on)
    vv.addEventListener('scroll', on)
    return () => { vv.removeEventListener('resize', on); vv.removeEventListener('scroll', on) }
  }, [])
  return gap
}
