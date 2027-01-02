// Prepare form (docs/plans/prepare-form.md; Maintainer, 2026-11-29: "I still
// don't understand how the form system works ... looks hard to deal
// with"): the PDF workspace's form tool, made as Acrobat's Prepare a
// form and Jotform's PDF editor are. A row of field kinds across the top
// of the pages; a kind pressed, then a click on the page drops a field
// of that kind at its usual size (a drag gives its box), in the file at
// once and selected. A selected field moves and resizes by its handles,
// nudges with the arrows, goes with Delete, and shows its properties in
// a small popover beside it (on a phone, in the sheet). Find fields
// proposes fields for a flat form; Preview tries the form in pdf.js's
// own widgets; Request signatures sends it.
//
// While preparing, pdf.js's fill-in widgets are hidden (forms.css), so a
// click never types into the field being placed; the fields are drawn
// as boxes of their own (Overlay). Every change is an edit (add_field,
// field_props, delete_field): one step of the toolbar's Undo each.
import { useEffect, useLayoutEffect, useMemo, useRef, useState, type KeyboardEvent as ReactKeyboardEvent } from 'react'
import { createPortal } from 'react-dom'
import { api, ApiError } from '../../api/client'
import { Icon } from '../../ui/icons'
import { Button, ErrorText, Field, ask } from '../../ui/ui'
import { pdfApi, type PDFOp } from './api'
import {
  addOps, alignOps, choicesOf, deleteOps, duplicateOps, freeBox, hiddenValues, kindFromField, kindOf, kinds, moveOps, nameFor, nudged, placed, proposalOps, widgetsOf,
  type Align, type FormField, type Kind, type Proposal,
} from './form'
import { FieldRules, type KeptDraft } from './FieldRules'
import type { Shape } from './Overlay'
import { summary } from './rules'
import { visibleCentre, type Box } from './viewer'
import { PanelHead, type PanelProps } from './Workspace'
import { requestHref } from '../signing/request'
import './forms.css'

// Selected is a field by name and which of its places (a radio button
// of a group).
type Selected = { name: string; widget: number }

// Keep the coordinates seen at the press. The fields that occupy them
// may still be saving, so the name and free space are chosen later.
type Placement = { page: number; size: [number, number] } & (
  | { kind: Kind; at: Box; automatic: boolean }
  | { copy: Selected }
)

// Text sizes offered (0 is Auto: the text fits the field).
const sizes = [0, 8, 9, 10, 11, 12, 14, 16, 18, 24]

export default function FormsPanel({ info, openNext, surface, mode, setMode, edit, drawn, setShapes, onClose, phone, find }: PanelProps) {
  const [listing, setListing] = useState<{ etag: string; fields: FormField[] } | null>(null)
  const fields = listing?.fields ?? null
  const [placements, setPlacements] = useState<Placement[]>([])
  const placing = useRef(false)
  const [changing, setChanging] = useState(0)
  const [kind, setKind] = useState<Kind | null>(null)
  const [selected, setSelected] = useState<Selected[]>([])
  // The box of a field being dragged or nudged, until its change is in.
  const [moving, setMoving] = useState<{ sel: Selected; box: Box } | null>(null)
  const movingRef = useRef(moving)
  movingRef.current = moving
  // A field being placed (its name is being read), shown at once.
  const [pending, setPending] = useState<{ page: number; box: Box } | null>(null)
  const [proposals, setProposals] = useState<Proposal[] | null>(null)
  const [skipped, setSkipped] = useState<Set<number>>(new Set())
  const [finding, setFinding] = useState(false)
  const [error, setError] = useState<unknown>(null)
  // Whether a field's Rules section is open, kept across its redraws.
  const [rulesOpen, setRulesOpen] = useState(false)
  // Rule limits typed and not yet left, by field: the properties are drawn
  // anew with each version of the file, and a value typed while another
  // change was saving must outlive that redraw (FieldRules).
  const ruleDrafts = useRef(new Map<string, KeptDraft>()).current
  // Text sizes set in this visit (the engine lists none to read back).
  const [sizeSet, setSizeSet] = useState<Record<string, number>>({})
  const preparing = mode === 'field'
  const viewer = surface.viewer

  useEffect(() => { void setMode('field') }, [])
  useEffect(() => {
    let gone = false
    pdfApi.fields(info.id).then((r) => {
      if (!gone) setListing({ etag: info.etag, fields: r.fields as unknown as FormField[] })
    }, (e) => {
      if (gone) return
      setPlacements([])
      setListing(null)
      setError(e)
    })
    return () => { gone = true }
  }, [info.etag])
  const byName = useMemo(() => new Map((fields ?? []).map((f) => [f.name, f])), [fields])
  // A selection whose field is gone (deleted, or undone) is let go.
  useEffect(() => {
    if (!fields) return
    setSelected((s) => s.filter((x) => { const f = byName.get(x.name); return !!f && x.widget < widgetsOf(f).length }))
  }, [fields])

  const pageSize = (n: number): [number, number] => {
    const one = viewer.getPageView(n - 1)?.viewport.clone({ scale: 1 })
    return one ? [one.width, one.height] : [Infinity, Infinity]
  }
  // change sends one edit: one step of Undo.
  const change = async (ops: PDFOp[]) => {
    if (!ops.length) return true
    setError(null)
    setChanging((n) => n + 1)
    try { return await edit(ops) } finally { setChanging((n) => n - 1) }
  }

  const cannotPlace = (message: string) => setError(new ApiError(0, 'field_placement', message))
  const queue = (request: Placement) => {
    if (!listing && error) return
    if (!request.size.every(Number.isFinite)) { cannotPlace('The page is still loading.'); return }
    setPlacements((q) => [...q, request])
    setKind(null)
  }
  const add = async (request: Placement, fields: FormField[]) => {
    const { page, size: [w, h] } = request
    const noRoom = () => cannotPlace(`No clear space for this field on page ${page}.`)
    if ('copy' in request) {
      const field = byName.get(request.copy.name)
      if (!field || widgetsOf(field)[request.copy.widget]?.page !== page) { cannotPlace('The selected field has changed.'); return }
      const d = duplicateOps(field, request.copy.widget, fields, w, h)
      if (!d) { noRoom(); return }
      if (await change(d.ops)) setSelected([{ name: d.name, widget: field.type === 'radio' ? widgetsOf(field).length : 0 }])
      return
    }
    const { kind: k, at, automatic } = request
    const desired = placed(at, k, w, h)
    const box = automatic ? freeBox(desired, page, fields, w, h) : desired
    if (!box) { noRoom(); return }
    setPending({ page, box })
    try {
      let label = ''
      try {
        const r = await api<{ names: string[] }>('POST', `/pdf/${info.id}/form/labels`, { page, rects: [box] })
        label = r.names[0] ?? ''
      } catch { /* no label: the kind's word */ }
      // A radio joins the selected radio's group.
      const one = selected.length === 1 ? byName.get(selected[0].name) : undefined
      const group = k === 'radio' && one?.type === 'radio' ? { name: one.name, values: one.export_values ?? [] } : undefined
      const name = group ? group.name : nameFor(k, label, byName.keys())
      if (await change(addOps(k, page, box, name, group))) {
        setSelected([{ name, widget: group ? widgetsOf(one!).length : 0 }])
      }
    } finally {
      setPending(null)
    }
  }
  // The workspace serialises saves, but a field's box and name are
  // decided before saving. Wait for the previous version's new fields
  // before making the next decision, even on two quick double taps.
  const next = placements[0]
  useEffect(() => {
    if (!next || placing.current || moving || changing || !listing || listing.etag !== info.etag) return
    placing.current = true
    void add(next, listing.fields).catch(setError).finally(() => {
      placing.current = false
      setPlacements((q) => q[0] === next ? q.slice(1) : q)
    })
  }, [next, moving, changing, listing, info.etag])
  useEffect(() => {
    if (!drawn || !preparing) return
    if (kind) queue({ kind, page: drawn.page, at: drawn.box, size: pageSize(drawn.page), automatic: false })
    else setSelected([])
  }, [drawn])

  // Escape lets the kind, then the selection, go.
  useEffect(() => {
    const key = (e: KeyboardEvent) => {
      if (e.key !== 'Escape' || !preparing) return
      if (kind) setKind(null)
      else setSelected([])
    }
    addEventListener('keydown', key)
    return () => removeEventListener('keydown', key)
  }, [kind, preparing])

  const commitMove = async (sel: Selected, box: Box) => {
    const f = byName.get(sel.name)
    if (!f) { setMoving(null); return }
    const ok = await change(moveOps(f, sel.widget, box))
    // Kept where it was put until the new version's fields come (below),
    // so the box never jumps back meanwhile; a refused move goes back.
    if (!ok) setMoving(null)
  }
  // A move the keys have made and not sent yet, and its timer.
  const nudge = useRef<{ sel: Selected; box: Box; timer: ReturnType<typeof setTimeout> } | null>(null)
  // sendNudge sends it now, before something else is moved or deleted;
  // a move of one of gone is dropped (moved on, or deleted).
  const sendNudge = (gone: Selected[]) => {
    const w = nudge.current
    if (!w) return
    clearTimeout(w.timer)
    nudge.current = null
    if (!gone.some((s) => s.name === w.sel.name && s.widget === w.sel.widget)) void commitMove(w.sel, w.box)
  }
  useEffect(() => { setMoving(nudge.current) }, [fields])
  // remove deletes the selected places: a group's buttons highest first
  // (so the numbers hold), a whole field once.
  const remove = async (sel: Selected[]) => {
    sendNudge(sel)
    const whole = new Set<string>()
    const ops: PDFOp[] = []
    for (const s of [...sel].sort((a, b) => b.widget - a.widget)) {
      const f = byName.get(s.name)
      if (!f || whole.has(f.name)) continue
      const o = deleteOps(f, s.widget)
      if (!o[0].widget) whole.add(f.name)
      ops.push(...o)
    }
    if (await change(ops)) setSelected([])
  }
  const nudgeKey = (sel: Selected, box: Box, page: number) => (e: ReactKeyboardEvent) => {
    if (e.key === 'Delete' || e.key === 'Backspace') {
      e.preventDefault()
      void remove(selected.length ? selected : [sel])
      return
    }
    const step = e.shiftKey ? 10 : 1
    const d: Record<string, [number, number]> = { ArrowLeft: [-step, 0], ArrowRight: [step, 0], ArrowUp: [0, -step], ArrowDown: [0, step] }
    const m = d[e.key]
    if (!m) return
    e.preventDefault()
    const [w, h] = pageSize(page)
    const cur = movingRef.current
    const next = nudged(cur && cur.sel.name === sel.name && cur.sel.widget === sel.widget ? cur.box : box, m[0], m[1], w, h)
    setMoving({ sel, box: next })
    // Saved once the keys rest, as one step.
    sendNudge([sel])
    nudge.current = { sel, box: next, timer: setTimeout(() => sendNudge([]), 500) }
  }

  const isSel = (name: string, i: number) => selected.some((s) => s.name === name && s.widget === i)
  const pick = (name: string, i: number, shift: boolean) => {
    setKind(null)
    if (shift) setSelected((s) => (s.some((x) => x.name === name && x.widget === i) ? s.filter((x) => !(x.name === name && x.widget === i)) : [...s, { name, widget: i }]))
    else setSelected([{ name, widget: i }])
  }

  // The fields over the pages while preparing; the proposals; the field
  // being placed.
  useEffect(() => {
    if (!preparing) { setShapes([]); return }
    const shapes: Shape[] = []
    for (const f of fields ?? []) {
      widgetsOf(f).forEach((w, i) => {
        const mine = moving && moving.sel.name === f.name && moving.sel.widget === i
        const box = mine ? moving.box : w.rect
        const sel = isSel(f.name, i)
        shapes.push({
          key: `pf:${f.name}:${i}`, page: w.page, box, kind: 'field', label: f.name,
          onClick: (e) => pick(f.name, i, e.shiftKey),
          // Handles only while no kind is pressed: then a press on the
          // page places, even beside the selected field.
          ...(sel && !kind ? {
            onMove: (b: Box) => setMoving({ sel: { name: f.name, widget: i }, box: b }),
            onDone: () => { const m = movingRef.current; if (m) { sendNudge([m.sel]); void commitMove(m.sel, m.box) } },
            corners: { keep: false },
            onKey: nudgeKey({ name: f.name, widget: i }, w.rect, w.page),
          } : {}),
          children: sel && selected.length === 1 && !phone && !mine && !kind ? <Popover key={f.name} {...propsFor(f)} /> : undefined,
        })
      })
    }
    proposals?.forEach((p, i) => shapes.push({
      key: `pp:${i}`, page: p.page, box: p.rect, kind: skipped.has(i) ? 'skipped' : 'proposal', label: p.name || p.kind,
      onClick: () => setSkipped((s) => { const n = new Set(s); if (n.has(i)) n.delete(i); else n.add(i); return n }),
    }))
    if (pending) shapes.push({ key: 'pf:new', page: pending.page, box: pending.box, kind: 'draft' })
    setShapes(shapes)
  }, [fields, selected, moving, proposals, skipped, pending, preparing, sizeSet, error, kind, rulesOpen])
  useEffect(() => () => setShapes([]), [])
  // The selected field takes the keys (arrows, Delete).
  useEffect(() => {
    if (selected.length !== 1 || phone || !preparing) return
    const s = selected[0]
    const t = requestAnimationFrame(() => {
      const el = document.querySelectorAll<HTMLElement>(`.pdf-overlay .pdf-shape.movable[aria-label="${CSS.escape(s.name)}"]`)[0]
      if (el && !el.contains(document.activeElement)) el.focus({ preventScroll: true })
    })
    return () => cancelAnimationFrame(t)
  }, [selected, fields])

  // Find fields: proposals over the pages, each kept or left out by a click.
  const findFields = async () => {
    setFinding(true)
    setError(null)
    try {
      const r = await api<{ fields: Proposal[] }>('POST', `/pdf/${info.id}/form/find`)
      setProposals(r.fields)
      setSkipped(new Set())
      setSelected([])
    } catch (e) {
      setError(e)
    } finally {
      setFinding(false)
    }
  }
  // Opened to make a form (Files, New, PDF form): fields are looked for
  // at once when the PDF has none yet.
  const asked = useRef(false)
  useEffect(() => {
    if (find && !asked.current && fields && fields.length === 0) {
      asked.current = true
      void findFields()
    }
  }, [fields])
  const kept = (proposals ?? []).length - skipped.size
  const addFound = async () => {
    const keep = (proposals ?? []).filter((_, i) => !skipped.has(i))
    if (await change(proposalOps(keep, byName.keys()))) { setProposals(null); setSkipped(new Set()) }
  }

  // What the properties form does (FieldProps, below).
  const propsFor = (field: FormField) => ({
    field, phone, size: sizeSet[field.name] ?? 0,
    change, rulesOpen, setRulesOpen, ruleDrafts,
    rename: async (next: string) => {
      if (byName.has(next)) { setError(new ApiError(422, 'field_name', `A field is already named ${next}`)); return false }
      const ok = await change([{ op: 'field_props', field: field.name, name: next }])
      if (ok) setSelected([{ name: next, widget: selected[0]?.widget ?? 0 }])
      return ok
    },
    resize: async (v: number) => { if (await change([{ op: 'field_props', field: field.name, fontSize: v }])) setSizeSet((m) => ({ ...m, [field.name]: v })) },
    duplicate: () => {
      const copy = selected[0]
      const page = widgetsOf(field)[copy.widget]?.page
      if (page) queue({ copy, page, size: pageSize(page) })
    },
    remove: () => void remove(selected),
  })

  const one = selected.length === 1 ? byName.get(selected[0].name) : undefined
  // The phone's sheet may still be scrolled down to another field's
  // choices. Show the new field's name below the sticky title.
  const body = useRef<HTMLDivElement>(null)
  useLayoutEffect(() => {
    const sheet = body.current?.closest('.pdf-panel')
    if (sheet && phone && one && preparing) sheet.scrollTop = 0
  }, [phone, preparing, one?.name, selected[0]?.widget])
  const several = selected.map((s) => byName.get(s.name)).filter((f): f is FormField => !!f)
  const align = (how: Align) => void change(alignOps(several, how))
  const strip = document.querySelector<HTMLElement>('.pdf-ws .pdf-te-strip')

  // A second press places the field near the centre of the view.
  const pressKind = (k: Kind) => {
    if (kind === k) {
      const c = visibleCentre(viewer)
      if (c) queue({ kind: k, page: c.page, at: [c.x, c.y, c.x, c.y], size: pageSize(c.page), automatic: true })
      else cannotPlace('The page is still loading.')
      return
    }
    setKind(k)
  }

  return (
    <div className="pdf-panel-body" ref={body}>
      <PanelHead title="Prepare form" onClose={onClose} />
      {strip && createPortal(
        <div className="pdf-form-bar" role="toolbar" aria-label="Form fields">
          {preparing && kinds.map((k) => (
            <button key={k.id} type="button" className="pdf-form-kind" aria-pressed={kind === k.id} title={k.label} onClick={() => pressKind(k.id)}>
              <Icon name={k.icon} size={18} /><span>{k.label}</span>
            </button>
          ))}
          <span className="pdf-form-gap" />
          <button type="button" className="pdf-form-kind" disabled={!!next} aria-pressed={!preparing} onClick={() => { setKind(null); setSelected([]); void setMode(preparing ? 'select' : 'field') }}>
            <Icon name="eye" size={18} /><span>Preview</span>
          </button>
        </div>, strip)}
      <div className="stack">
        {proposals ? (
          <>
            <h3>{proposals.length ? `${kept} of ${proposals.length} fields found` : 'No fields found'}</h3>
            <div className="actions">
              {proposals.length > 0 && <Button kind="primary" disabled={kept === 0} onClick={() => void addFound()}>Add fields</Button>}
              <Button onClick={() => { setProposals(null); setSkipped(new Set()) }}>{proposals.length ? 'Discard' : 'Close'}</Button>
            </div>
          </>
        ) : (
          <Button icon="sparkles" busy={finding} onClick={() => void findFields()}>Find fields</Button>
        )}
        {several.length > 1 && preparing && (
          <div className="actions" role="group" aria-label="Align">
            <Button icon="alignLeft" onClick={() => align('left')}>Left</Button>
            <Button icon="arrowUp" onClick={() => align('top')}>Top</Button>
            <Button icon="resize" onClick={() => align('size')}>Same size</Button>
            <Button icon="trash" onClick={() => void remove(selected)}>Delete</Button>
          </div>
        )}
        {phone && one && preparing && <FieldProps key={one.name} {...propsFor(one)} />}
        <ErrorText error={error} />
      </div>
      <h3>Fields ({fields?.length ?? '…'})</h3>
      <ul className="pdf-list pdf-field-list">
        {fields?.map((f) => (
          <li key={f.name}>
            <button type="button" aria-pressed={selected.some((s) => s.name === f.name)} onClick={(e) => {
              if (!preparing) void setMode('field')
              pick(f.name, 0, e.shiftKey)
              const w = widgetsOf(f)[0]
              if (w) viewer.scrollPageIntoView({ pageNumber: w.page, destArray: [null, { name: 'XYZ' }, w.rect[0], pageSize(w.page)[1] - w.rect[1] + 40, null] })
            }}>
              <span>{f.name}</span><span className="muted">{[kindOf(kindFromField(f)).label, summary(f.rules), f.required ? 'required' : ''].filter(Boolean).join(', ')}</span>
            </button>
          </li>
        ))}
      </ul>
      <div className="stack">
        {info.canShare && !!fields?.some((f) => f.type === 'signature') && (
          <Button icon="signature" disabled={!!next} onClick={() => openNext(requestHref(info.id))}>Request signatures</Button>
        )}
        {!!fields?.length && (
          <Button disabled={!!next} onClick={async () => {
            if (await ask('Flatten the form? Its values become part of the page and can no longer be changed.', 'Flatten', false)) {
              await change([{ op: 'flatten' }])
            }
          }}>Flatten form</Button>
        )}
      </div>
    </div>
  )
}

type FieldPropsProps = {
  field: FormField
  phone: boolean
  size: number
  change: (ops: PDFOp[]) => Promise<boolean>
  rename: (next: string) => Promise<boolean>
  resize: (v: number) => Promise<void>
  duplicate: () => void
  remove: () => void
  rulesOpen: boolean
  setRulesOpen: (open: boolean) => void
  ruleDrafts: Map<string, KeptDraft>
}

// Popover is the selected field's properties beside it. Its keys and
// presses stay its own: the field around it moves on a press and takes
// the arrows and Delete.
function Popover(p: FieldPropsProps) {
  return (
    <div className="pdf-field-pop" data-surface="popover" role="dialog" aria-label="Field properties" onPointerDown={(e) => e.stopPropagation()} onClick={(e) => e.stopPropagation()}
      onKeyDown={(e) => e.stopPropagation()}>
      <FieldProps {...p} />
    </div>
  )
}

// FieldProps is a field's properties: its name (from its label),
// required, a text field's rules (FieldRules), a drop-down's choices,
// the text size; Duplicate and Delete.
// The name and the choices are sent when they are left (or on Enter).
export function FieldProps({ field, phone, size, change, rename, resize, duplicate, remove, rulesOpen, setRulesOpen, ruleDrafts }: FieldPropsProps) {
  const k = kindFromField(field)
  const [name, setName] = useState(field.name)
  const [choices, setChoices] = useState(choicesOf(field).join('\n'))
  // Shown at once; the file's own value comes back with the new version.
  const [required, setRequired] = useState(!!field.required)
  // The values follow the file's when a new version brings them (an
  // undo, a change made elsewhere).
  const listed = choicesOf(field).join('\n')
  useEffect(() => { setRequired(!!field.required) }, [field.required])
  // Not over choices being typed: a new drop-down's own two choices came
  // with the version that made it, after the box had shown none, and
  // replaced what was typed meanwhile, which was then never sent
  // (pdf-forms.spec in Safari's engine, 2026-12-11). Typed choices are
  // the person's until they leave the box.
  const typed = useRef(false)
  useEffect(() => { if (!typed.current) setChoices(listed) }, [listed])
  const commitName = async () => {
    // Left as it was: a name with a dot in it stays too.
    if (name === field.name) return
    const next = name.replace(/\./g, ' ').replace(/\s+/g, ' ').trim()
    if (!next || next === field.name || !(await rename(next))) setName(field.name)
  }
  const commitChoices = async () => {
    typed.current = false
    const list = choices.split('\n').map((c) => c.trim()).filter(Boolean)
    if (!list.length || list.join('\n') === choicesOf(field).join('\n')) return
    await change([{ op: 'field_props', field: field.name, options: list }])
  }
  const hidden = hiddenValues(field)
  const id = `pdf-choices-${phone ? 'sheet' : 'pop'}`
  return (
    <div className="stack pdf-field-props">
      <Field label="Name" value={name} maxLength={200} onChange={(e) => setName(e.target.value)} onBlur={() => void commitName()}
        onKeyDown={(e) => { if (e.key === 'Enter') { e.preventDefault(); void commitName() } }} />
      <label className="check-row"><input type="checkbox" checked={required}
        onChange={(e) => {
          const on = e.target.checked
          setRequired(on)
          void change([{ op: 'field_props', field: field.name, required: on }]).then((ok) => { if (!ok) setRequired(!on) })
        }} /> Required</label>
      {field.type === 'text' && <FieldRules key={field.name} field={field} change={change} open={rulesOpen} setOpen={setRulesOpen} drafts={ruleDrafts} />}
      {k === 'combo' && (
        <div className="field">
          <label htmlFor={id}>Choices</label>
          <textarea id={id} rows={4} readOnly={hidden} value={choices} onChange={(e) => { typed.current = true; setChoices(e.target.value) }} onBlur={() => void commitChoices()} />
          {hidden && <p className="pdf-note">These choices have hidden values and cannot be changed here</p>}
        </div>
      )}
      {(k === 'text' || k === 'date' || k === 'datesigned' || k === 'combo') && (
        <label className="pdf-label">Text size
          <select value={size} onChange={(e) => void resize(Number(e.target.value))}>
            {sizes.map((s) => <option key={s} value={s}>{s === 0 ? 'Auto' : `${s} pt`}</option>)}
          </select>
        </label>
      )}
      <div className="actions">
        <Button icon="duplicate" disabled={hidden} onClick={duplicate}>Duplicate</Button>
        <Button icon="trash" onClick={remove}>Delete</Button>
      </div>
    </div>
  )
}
