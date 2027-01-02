// The grid: a table's rows as cells, as Excel, Google Sheets and
// Microsoft Lists' grid view. Every row is reachable by scrolling; only
// the rows in view (and a few either side) and the columns in view are
// drawn, the header and the first column stay put. A cell is chosen with
// a click or the arrows and typed into (Enter or typing starts, Enter or
// Tab saves and moves, Escape leaves); Shift widens the choice to a block,
// which copies to and pastes from Excel and Google Sheets as text, clears
// with Delete and fills down with Ctrl+D. Ctrl+Z undoes. A range of cells
// is the grid's own; choosing rows for bulk actions is the row's number
// slot, through ui/selection (AGENTS.md, "Lists").
import { memo, useCallback, useEffect, useId, useLayoutEffect, useMemo, useRef, useState, type ClipboardEvent, type CSSProperties, type KeyboardEvent, type PointerEvent as ReactPointerEvent, type ReactElement, type ReactNode, type RefObject } from 'react'
import { flushSync } from 'react-dom'
import { SelectMark, type SelectionApi } from '../../ui/selection'
import { Icon } from '../../ui/icons'
import { Button, IconButton, toast } from '../../ui/ui'
import { formatValue, readNumber, toLocal, ValueInput, type Names } from './columns'
import type { RowStore } from './rows'
import { RowMarks } from './marks'
import { useMedia } from '../../lib/media'
import { colourOf, type Column, type Row, type Summary } from './tapi'

// What the first look at a table does without (late.ts), fetched once the
// grid stands (TableView) or by the first need of it, and kept here so that
// a copy can be answered within its event.
let more: typeof import('./late') | undefined
export const late = async () => (more = await import('./late'))

export const ROW_H = 36
const HEAD_H = 36
const NUM_W = 64
// Rows drawn beyond the view at each edge. The window is drawn in the
// frame that scrolled (flushSync in the measure below), so these only
// cover what the compositor scrolls before the main thread draws: a few
// rows, not a screen (each drawn row is layout, paint and compositing
// work every frame).
const OVERSCAN = 4

// GridCol is a shown column: a made one (col) or a built-in value.
export type GridCol = { key: string; title: string; kind: Column['kind'] | 'builtin'; col: Column; width: number; builtin: boolean }

// A cell's place: row index, shown column index.
type At = { r: number; c: number }

export type Change = { row: Row; data: Record<string, unknown> }

export type GridProps = {
  store: RowStore
  cols: GridCol[]
  /** Saves changed values of rows (several for a paste or a fill). */
  save: (changes: Change[]) => void
  /** Adds rows after the last one (a paste beyond it); joined: one step of undo with the change just saved. */
  add: (rows: Record<string, unknown>[], joined?: boolean) => void
  undo: () => void
  canAdd: boolean
  open: (i: number) => void
  sel: SelectionApi<number>
  /** Groups in order with their counts: a header row before each. */
  groups?: { value: string | null; count: number }[]
  groupCol?: GridCol
  /** The summary row's figures (null until they come); drawn when a column has a summary. */
  summary: Summary | null
  summaries: Record<string, string>
  onWidth: (key: string, width: number) => void
  onHeader: (c: GridCol, x: number, y: number) => void
  onFooter: (c: GridCol, x: number, y: number) => void
  onAddColumn?: () => void
  /** A cell's editor opened (true) or closed: the table's view holds others' changes back meanwhile. */
  onEditing?: (editing: boolean) => void
  label: string
}

// Flat places: rows, with a header row before each group.
type Place = { head: true; g: number } | { head: false; i: number }

function places(total: number, groups?: { count: number }[]) {
  if (!groups?.length) return { count: total, at: (p: number): Place => ({ head: false, i: p }), of: (i: number) => i }
  const starts: number[] = []
  let p = 0
  for (const g of groups) {
    starts.push(p)
    p += g.count + 1
  }
  const at = (q: number): Place => {
    let lo = 0, hi = starts.length - 1
    while (lo < hi) {
      const mid = (lo + hi + 1) >> 1
      if (starts[mid] <= q) lo = mid
      else hi = mid - 1
    }
    const i = q - starts[lo]
    if (i === 0) return { head: true, g: lo }
    let before = 0
    for (let g = 0; g < lo; g++) before += groups[g].count
    return { head: false, i: before + i - 1 }
  }
  const of = (row: number) => {
    let before = 0
    for (let g = 0; g < groups.length; g++) {
      if (row < before + groups[g].count) return starts[g] + 1 + row - before
      before += groups[g].count
    }
    return row + groups.length
  }
  return { count: p, at, of }
}

// colRange is the shown columns after the frozen first one that a
// sideways scroll of left brings into a view width wide: [c0, c1).
function colRange(lefts: number[], n: number, left: number, width: number) {
  let c0 = 1, c1 = n
  const fixed = NUM_W + (n ? lefts[1] - lefts[0] : 0)
  for (let c = 1; c < n; c++) if (lefts[c + 1] > left + fixed) { c0 = c; break }
  for (let c = c0; c < n; c++) if (lefts[c] > left + width) { c1 = c; break }
  return { c0, c1 }
}

// The columns' window: the view's size and the columns in view. It
// changes only when a column crosses the view's edge or the view is
// resized; the rows' window is Body's own (below), so a vertical scroll
// never draws the header, the footer or the grid's own element again
// (docs/performance.md, "The grid's scroll").
type ColWin = { h: number; w: number; left: number; c0: number; c1: number }

export function Grid(props: GridProps) {
  const { store, cols, sel } = props
  const box = useRef<HTMLDivElement>(null)
  const [active, setActive] = useState<At>({ r: 0, c: 0 })
  const [anchor, setAnchor] = useState<At | null>(null)
  // The cell being typed in, with its row as it was when typing began:
  // the value goes to that row even if others' changes moved it.
  const [editing, setEditing] = useState<{ at: At; text?: string; row?: Row } | null>(null)
  // Saves what the open editor holds: a press on another cell does.
  const leave = useRef(() => {})
  const onEditing = props.onEditing
  useEffect(() => { onEditing?.(!!editing) }, [editing, onEditing])
  // The row under a mouse: a row is two parts (the frozen pane's and the
  // rest), so its hover is the grid's state, not CSS :hover.
  const [hover, setHover] = useState(-1)
  // Without a hover (a touch screen) every row shows its Open button; with
  // a mouse only the row under it has one, which a row's elements then
  // lack as rows stream past.
  const touch = useMedia('(hover: none)')
  const dragging = useRef(false)
  // The row parts' ids, for aria-owns.
  const ids = useId()
  // The selection's pointer and focus handling goes on the grid; its keys
  // only where the grid's own do not apply (onKeyDown below).
  const { ref: selRef, onKeyDown: _selKeys, ...selProps } = sel.listProps
  // The scroller as state too, for Body: a child's layout effect runs
  // before its parent's ref is set, so Body waits for the element itself.
  const [scroller, setScroller] = useState<HTMLDivElement | null>(null)
  const setBox = useCallback((el: HTMLDivElement | null) => { box.current = el; selRef(el); setScroller(el) }, [selRef])
  const total = store.total
  const flat = useMemo(() => places(total, props.groups), [total, props.groups])
  const lefts = useMemo(() => {
    const out: number[] = []
    let x = NUM_W
    for (const c of cols) { out.push(x); x += c.width }
    out.push(x)
    return out
  }, [cols])
  const fullW = lefts[lefts.length - 1]
  const geo = useRef(lefts)
  geo.current = lefts

  // The view's size and sideways scroll, read on scroll and resize; the
  // state is set only when the columns drawn or the size change.
  const [win, setWin] = useState<ColWin>({ h: 800, w: 1200, left: 0, c0: 1, c1: 0 })
  useLayoutEffect(() => {
    const el = box.current
    if (!el) return
    let frame = 0
    const measure = () => {
      cancelAnimationFrame(frame)
      frame = requestAnimationFrame(() => {
        const ls = geo.current
        const h = el.clientHeight, w = el.clientWidth, left = el.scrollLeft
        const { c0, c1 } = colRange(ls, ls.length - 1, left, w)
        setWin((v) => (v.h === h && v.w === w && v.c0 === c0 && v.c1 === c1 ? v : { h, w, left, c0, c1 }))
      })
    }
    measure()
    el.addEventListener('scroll', measure, { passive: true })
    const ro = new ResizeObserver(measure)
    ro.observe(el)
    return () => { el.removeEventListener('scroll', measure); ro.disconnect(); cancelAnimationFrame(frame) }
  }, [])
  // Columns change without a scroll (added, hidden, widened): their range
  // is taken from the current widths at the scroll's last place.
  const { c0, c1 } = useMemo(() => colRange(lefts, cols.length, win.left, win.w), [lefts, cols.length, win.left, win.w])

  const rowCount = total
  const clampAt = useCallback((a: At): At => ({ r: Math.max(0, Math.min(rowCount - 1 + (props.canAdd ? 1 : 0), a.r)), c: Math.max(0, Math.min(cols.length - 1, a.c)) }), [rowCount, cols.length, props.canAdd])

  // Keep the active cell in view.
  const reveal = useCallback((a: At) => {
    const el = box.current
    if (!el) return
    const top = HEAD_H + flat.of(a.r) * ROW_H
    if (top < el.scrollTop + HEAD_H) el.scrollTop = top - HEAD_H
    else if (top + ROW_H > el.scrollTop + el.clientHeight - ROW_H) el.scrollTop = top + 2 * ROW_H - el.clientHeight
    if (a.c > 0) {
      const l = lefts[a.c], r = lefts[a.c + 1]
      const fixed = NUM_W + (cols[0]?.width ?? 0)
      if (l < el.scrollLeft + fixed) el.scrollLeft = l - fixed
      else if (r > el.scrollLeft + el.clientWidth) el.scrollLeft = r - el.clientWidth
    }
  }, [flat, lefts, cols])

  const range = useMemo(() => {
    const a = anchor ?? active
    return { r0: Math.min(a.r, active.r), r1: Math.max(a.r, active.r), c0: Math.min(a.c, active.c), c1: Math.max(a.c, active.c) }
  }, [anchor, active])

  // The chosen cells are a place, but mean the rows there: when rows come
  // in, go or are sorted anew, the chosen cell stays with its row, and a
  // block whose rows are no longer the same is let go, so that Delete, a
  // paste or Ctrl+D never works on rows nobody chose.
  const chosen = useRef(new Map<number, number>())
  const { at: rowAt, indexOf } = store
  useLayoutEffect(() => {
    const ids = chosen.current
    for (const r of ids.keys()) if (r < range.r0 || r > range.r1) ids.delete(r)
    for (let r = range.r0; r <= range.r1; r++) {
      const id = rowAt(r)?.id
      if (id === undefined) continue
      const was = ids.get(r)
      if (was === undefined) { ids.set(r, id); continue }
      if (was === id) continue
      const mine = ids.get(active.r)
      const to = mine === undefined ? -1 : indexOf(mine)
      ids.clear()
      setAnchor(null)
      if (to >= 0) setActive((a) => ({ r: to, c: a.c }))
      return
    }
  }, [range, active.r, rowAt, indexOf, store.version])

  const move = useCallback((to: At, extend = false) => {
    const t = clampAt(to)
    if (extend) setAnchor((a) => a ?? active)
    else setAnchor(null)
    setActive(t)
    reveal(t)
  }, [active, clampAt, reveal])

  const editable = (r: number, c: number) => {
    const row = store.at(r)
    const gc = cols[c]
    return !!row && row.canEdit && !gc.builtin && gc.kind !== 'calculated'
  }

  // whole runs what works on rows r0 to r1 once all of them (and the code
  // for it, late.ts) are held, at once when they are. Rows that cannot be
  // fetched, or were moved by someone else meanwhile, leave everything as
  // it was: never a part of it done without a word.
  type Late = NonNullable<typeof more>
  const ready = (r0: number, r1: number): Promise<Late> | undefined => {
    const were = new Map(chosen.current)
    const rows = store.load(r0, Math.min(r1, total - 1))
    return rows || !more ? Promise.all([late(), rows]).then(([m]) => {
      if (store.count() !== total || [...were].some(([r, id]) => store.at(r)?.id !== id)) throw new Error('The rows changed meanwhile')
      return m
    }) : undefined
  }
  const whole = (r0: number, r1: number, run: (m: Late) => void) => {
    const wait = ready(r0, r1)
    if (!wait) return run(more!)
    wait.then(run, () => toast('Nothing changed: not all the rows could be fetched'))
  }

  // The values of the chosen block, as changes to save.
  const changesFor = (fn: (r: number, c: number, row: Row) => unknown): Change[] => {
    const out: Change[] = []
    for (let r = range.r0; r <= range.r1; r++) {
      const row = store.at(r)
      if (!row || !row.canEdit) continue
      const data: Record<string, unknown> = {}
      for (let c = range.c0; c <= range.c1; c++) {
        if (!editable(r, c)) continue
        const v = fn(r, c, row)
        if (v !== undefined) data[cols[c].key] = v
      }
      if (Object.keys(data).length) out.push({ row, data })
    }
    return out
  }

  // began: the row as it was when typing began; none for a new row.
  const commit = (at: At, value: unknown, began?: Row) => {
    const row = began && (store.find(began.id) ?? began)
    setEditing(null)
    box.current?.focus({ preventScroll: true })
    if (value === undefined) return
    if (!row) {
      if (props.canAdd && value !== null) props.add([{ [cols[at.c].key]: value }])
      return
    }
    if (JSON.stringify(row.data[cols[at.c].key] ?? null) === JSON.stringify(value ?? null)) return
    props.save([{ row, data: { [cols[at.c].key]: value } }])
  }

  const startEdit = (at: At, text?: string) => {
    const gc = cols[at.c]
    if (at.r >= total ? !props.canAdd || gc.builtin || gc.kind === 'calculated' : !editable(at.r, at.c)) return
    if (gc.kind === 'boolean' && text === undefined) {
      const row = store.at(at.r)
      commit(at, !(row?.data[gc.key]), row)
      return
    }
    setEditing({ at, text, row: store.at(at.r) })
  }

  const onKeyDown = (e: KeyboardEvent<HTMLDivElement>) => {
    if (editing) return
    const t = e.target as HTMLElement
    // A row's number slot keeps the selection's own keys (arrows move
    // between rows, Space selects, Enter opens).
    if (t.closest('[data-sel-index]')) return sel.onKeyDown(e)
    // The header's and the footer's buttons have keys of their own.
    if (t.closest('button')) return
    const mod = e.ctrlKey || e.metaKey
    const { r, c } = active
    const page = Math.max(1, Math.floor((box.current?.clientHeight ?? 400) / ROW_H) - 2)
    switch (e.key) {
      case 'ArrowDown': e.preventDefault(); return move({ r: mod ? total - 1 : r + 1, c }, e.shiftKey)
      case 'ArrowUp': e.preventDefault(); return move({ r: mod ? 0 : r - 1, c }, e.shiftKey)
      case 'ArrowRight': e.preventDefault(); return move({ r, c: mod ? cols.length - 1 : c + 1 }, e.shiftKey)
      case 'ArrowLeft': e.preventDefault(); return move({ r, c: mod ? 0 : c - 1 }, e.shiftKey)
      case 'PageDown': e.preventDefault(); return move({ r: r + page, c }, e.shiftKey)
      case 'PageUp': e.preventDefault(); return move({ r: r - page, c }, e.shiftKey)
      case 'Home': e.preventDefault(); return move({ r: mod ? 0 : r, c: 0 }, e.shiftKey)
      case 'End': e.preventDefault(); return move({ r: mod ? total - 1 : r, c: cols.length - 1 }, e.shiftKey)
      case 'Tab':
        // Past the first or last column, Tab leaves the grid.
        if (c === (e.shiftKey ? 0 : cols.length - 1)) return
        e.preventDefault()
        return move({ r, c: c + (e.shiftKey ? -1 : 1) })
      case 'Enter':
        e.preventDefault()
        if (e.shiftKey) return move({ r: r - 1, c })
        return startEdit(active)
      case 'F2': e.preventDefault(); return startEdit(active)
      case ' ':
        if (cols[c]?.kind === 'boolean') { e.preventDefault(); return startEdit(active) }
        if (e.shiftKey) { e.preventDefault(); return }
        break
      case 'Escape':
        if (anchor) { e.preventDefault(); setAnchor(null); return }
        return sel.onKeyDown(e)
      case 'Delete': case 'Backspace': {
        e.preventDefault()
        return whole(range.r0, range.r1, () => {
          const ch = changesFor(() => null)
          if (ch.length) props.save(ch)
        })
      }
    }
    if (mod && (e.key === 'd' || e.key === 'D')) {
      // Fill down: the block's first row into the rows under it.
      e.preventDefault()
      return whole(range.r0, range.r1, () => {
        const top = store.at(range.r0)
        if (!top) return
        const ch = changesFor((rr, cc) => (rr === range.r0 ? undefined : top.data[cols[cc].key] ?? null))
        if (ch.length) props.save(ch)
      })
    }
    if (mod && (e.key === 'z' || e.key === 'Z') && !e.shiftKey) { e.preventDefault(); return props.undo() }
    if (mod && (e.key === 'a' || e.key === 'A')) { e.preventDefault(); return sel.selectAll() }
    if (!mod && !e.altKey && e.key.length === 1) {
      // Typing starts editing with what was typed. The field of a small form
      // takes the key itself: it has the focus before the browser types it.
      if (['note', 'person', 'lookup'].includes(cols[c]?.kind)) return flushSync(() => startEdit(active, e.key))
      e.preventDefault()
      startEdit(active, e.key)
    }
  }

  const copied = (m: Late) => m.copyBlock(range, (r, c) => {
    const row = store.at(r), gc = cols[c]
    return row ? makerName(row, gc, store.names) ?? m.cellText(gc.col, valueOf(row, gc), store.names) : ''
  })
  const onCopy = (e: ClipboardEvent) => {
    if (editing) return
    e.preventDefault()
    const wait = ready(range.r0, range.r1)
    if (!wait) return e.clipboardData.setData('text/plain', copied(more!))
    // The event's own clipboard is gone by the time the rows have come: the
    // browser is given the text as a promise, still within the key press.
    const text = wait.then((m) => new Blob([copied(m)], { type: 'text/plain' }))
    text.catch(() => { /* said below */ })
    const put = async () => navigator.clipboard.write([new ClipboardItem({ 'text/plain': text })])
    const n = range.r1 - range.r0 + 1
    put().then(() => toast(n === 1 ? 'Copied' : `${n} rows copied`), () => toast('Not copied'))
  }

  const onPaste = (e: ClipboardEvent) => {
    // A picture, say, has no text: nothing is emptied for it.
    if (editing || !e.clipboardData.types.includes('text/plain')) return
    // Read now: the event's clipboard is empty once it is over.
    const text = e.clipboardData.getData('text/plain')
    e.preventDefault()
    const paste = (m: Late) => {
      const p = m.pasteAt(text, range, active)
      whole(p.r0, p.r1, () => {
        const { changes, fresh, left } = m.pasted(p, cols, store, props.canAdd)
        if (changes.length) props.save(changes)
        if (fresh.length) props.add(fresh, changes.length > 0)
        if (left) toast(left === 1 ? '1 value could not be pasted' : `${left} values could not be pasted`)
      })
    }
    if (more) paste(more)
    else whole(range.r0, range.r1, paste)
  }

  // A cell carries its column; its row part carries the row (one
  // attribute a row, not one a cell, to change as slots take new rows).
  const cellAt = (e: ReactPointerEvent): At | null => {
    const el = (e.target as HTMLElement).closest<HTMLElement>('[data-c]')
    const r = el?.parentElement?.dataset.r
    return el && r !== undefined ? { r: Number(r), c: Number(el.dataset.c) } : null
  }

  const bodyH = HEAD_H + (flat.count + (props.canAdd ? 1 : 0)) * ROW_H + ROW_H

  // The summary row shows once a column has a summary (a column's menu
  // picks one): an empty band of footer is noise.
  const foot = Object.keys(props.summaries).length > 0
  const ed = editing
  const edCol = ed ? cols[ed.at.c] : null
  const edRow = ed ? ed.row ?? store.at(ed.at.r) : undefined
  const editor = ed && edCol && (
    <CellEditor key={`${ed.at.r}:${ed.at.c}`} gc={edCol} row={edRow} text={ed.text} names={store.names} leave={leave}
      // The first column's editor sits in the frozen pane, whose tops start under the header.
      style={{ top: (ed.at.c === 0 ? 0 : HEAD_H) + flat.of(ed.at.r) * ROW_H, left: lefts[ed.at.c], minWidth: edCol.width }}
      done={(v, go) => {
        commit(ed.at, v, ed.row)
        if (go) move({ r: ed.at.r + (go === 'down' ? 1 : 0), c: ed.at.c + (go === 'right' ? 1 : go === 'left' ? -1 : 0) })
      }}
      cancel={() => { setEditing(null); box.current?.focus({ preventScroll: true }) }} />
  )
  // The rows' height under the header, less the footer's when there is one.
  const linesH = bodyH - HEAD_H - (foot ? HEAD_H : 0)

  return (
    <div className="tg" {...selProps} ref={setBox} role="grid" aria-label={props.label} aria-rowcount={total + 1} aria-colcount={cols.length + 1}
      tabIndex={0} onKeyDown={onKeyDown} onCopy={onCopy} onPaste={onPaste}
      onPointerDown={(e) => {
        const at = cellAt(e)
        if (!at || e.button !== 0) return
        // Another cell pressed while typing: the value is saved first. Taking
        // the editor away would lose it, as React drops the blur of an
        // element it removes.
        if (editing && (editing.at.r !== at.r || editing.at.c !== at.c)) leave.current()
        dragging.current = true
        move(at, e.shiftKey)
      }}
      onPointerMove={(e) => {
        if (!dragging.current || !(e.buttons & 1)) return
        const at = cellAt(e)
        if (at && (at.r !== active.r || at.c !== active.c)) { setAnchor((a) => a ?? active); setActive(clampAt(at)) }
      }}
      onPointerOver={(e) => {
        if (e.pointerType !== 'mouse') return
        const el = (e.target as HTMLElement).closest<HTMLElement>('[data-r]')
        const r = el ? Number(el.dataset.r) : -1
        setHover((h) => (h === r ? h : r))
      }}
      onPointerLeave={() => setHover(-1)}
      onPointerUp={() => { dragging.current = false }}
      onDoubleClick={(e) => { const at = cellAt(e as unknown as ReactPointerEvent); if (at) startEdit(at) }}>
      <div className="tg-body" style={{ height: bodyH, width: fullW + 48 }}>
        <div className="tg-head" role="row" style={{ width: fullW + 48 }}>
          <div className="tg-num tg-hc" role="columnheader" aria-label="Row" style={{ width: NUM_W }}>
            <SelectMark on={sel.allSelected} tab={false} label="all rows" onPick={() => (sel.allSelected ? sel.clear() : sel.selectAll())} />
          </div>
          {cols.map((gc, c) => (c === 0 || (c >= c0 && c < c1)) && (
            <HeaderCell key={gc.key} gc={gc} left={lefts[c]} frozen={c === 0} onWidth={props.onWidth} onMenu={props.onHeader} />
          ))}
          {props.onAddColumn && (
            <div className="tg-hc tg-add-col" style={{ left: fullW, width: 48 }}>
              <IconButton icon="plus" label="Add column" onClick={props.onAddColumn} />
            </div>
          )}
        </div>
        <Body scroller={scroller} store={store} version={store.version} flat={flat} cols={cols} lefts={lefts} c0={c0} c1={c1} h={win.h}
          sel={sel} range={range} active={active} hover={hover} touch={touch} ids={ids} open={props.open} canAdd={props.canAdd}
          groups={props.groups} groupCol={props.groupCol} editor={editor || null} editorFrozen={ed?.at.c === 0} linesH={linesH} />
        {foot && (
          <div className="tg-foot" role="row" style={{ width: fullW + 48 }}>
            <div className="tg-num tg-fc" style={{ width: NUM_W }}>{props.summary ? props.summary.total : ''}</div>
            {cols.map((gc, c) => (c === 0 || (c >= c0 && c < c1)) && (
              <button key={gc.key} type="button" className={`tg-fc${c === 0 ? ' frozen' : ''}`} style={{ left: lefts[c], width: gc.width }}
                aria-label={`Summary of ${gc.title}`} onClick={(e) => props.onFooter(gc, e.clientX, e.clientY)}>
                <SummaryText gc={gc} fn={props.summaries[gc.key]} summary={props.summary} names={store.names} />
              </button>
            ))}
          </div>
        )}
      </div>
    </div>
  )
}

// Body is the grid's rows: the frozen pane (numbers and the first column,
// one sticky layer) and the rest of the cells, with the column lines, the
// new row and the cell editor. It keeps the rows' window itself: a
// vertical scroll draws Body alone, in the frame that scrolled.
type BodyProps = {
  scroller: HTMLDivElement | null; store: RowStore; version: number; flat: ReturnType<typeof places>; cols: GridCol[]; lefts: number[]
  c0: number; c1: number; h: number; sel: SelectionApi<number>; range: { r0: number; r1: number; c0: number; c1: number }; active: At
  hover: number; touch: boolean; ids: string; open: (i: number) => void; canAdd: boolean
  groups?: { value: string | null; count: number }[]; groupCol?: GridCol; editor: ReactNode; editorFrozen: boolean; linesH: number
}

const Body = memo(function Body({ scroller, store, flat, cols, lefts, c0, c1, h, sel, range, active, hover, touch, ids, open, canAdd, groups, groupCol,
  editor, editorFrozen, linesH }: BodyProps) {
  // The first row in view, set only when a row crosses the top edge.
  const [r, setR] = useState(0)
  useLayoutEffect(() => {
    const el = scroller
    if (!el) return
    let frame = 0
    const measure = () => {
      cancelAnimationFrame(frame)
      frame = requestAnimationFrame(() => {
        const at = Math.floor(el.scrollTop / ROW_H)
        // Drawn now, before this frame paints: left to React's scheduler
        // the rows came a frame late and the edges showed blank.
        flushSync(() => setR(at))
      })
    }
    measure()
    el.addEventListener('scroll', measure, { passive: true })
    return () => { el.removeEventListener('scroll', measure); cancelAnimationFrame(frame) }
  }, [scroller])
  const total = store.total
  const inView = Math.ceil(h / ROW_H) + 1
  const first = Math.max(0, r - OVERSCAN)
  const last = Math.min(flat.count, r + inView + OVERSCAN)
  // Rows are drawn in a fixed pool of slots (place mod pool): a row
  // scrolled in takes the elements of the one scrolled out, so a frame
  // changes text and attributes instead of making and dropping elements.
  // The pool is exactly the most places drawn (last - first), so the place
  // coming in always finds the slot of the one going out.
  const pool = inView + 2 * OVERSCAN

  // Fetch the windows of the rows drawn (a group's header line holds no
  // row: the row after it, or before it at the end).
  useEffect(() => {
    if (!total) return
    const rowAt = (p: number, step: number) => {
      for (let q = p; q >= 0 && q < flat.count; q += step) {
        const pl = flat.at(q)
        if (!pl.head) return pl.i
      }
      return step > 0 ? total - 1 : 0
    }
    store.want(rowAt(first, 1), rowAt(Math.max(first, last - 1), -1))
  }, [first, last, total, flat, store])

  const fullW = lefts[lefts.length - 1]
  const frozenW = cols.length ? lefts[1] : NUM_W
  // Both lists are in slot order, not place order: a slot's element then
  // stays where it is in the page while its row changes (in place order the
  // slots rotate, and React would move every row's elements each frame).
  const frozen: (ReactElement | null)[] = new Array(pool).fill(null)
  const rest: (ReactElement | null)[] = new Array(pool).fill(null)
  for (let p = first; p < last; p++) {
    const pl = flat.at(p)
    const top = p * ROW_H
    const slot = p % pool
    if (pl.head) {
      const g = groups![pl.g]
      const name = groupCol ? formatValue(groupCol.col, groupValue(groupCol, g.value), store.names) : g.value
      frozen[slot] = (
        <div key={slot} className="tg-group" role="row" style={{ top }}>
          <div className="tg-group-name" role="rowheader"><span>{name || '(Empty)'}</span><span className="muted">{g.count}</span></div>
        </div>
      )
      rest[slot] = <div key={slot} className="tg-band" style={{ top: HEAD_H + top, width: fullW }} />
      continue
    }
    const i = pl.i
    const row = store.at(i)
    const inRange = i >= range.r0 && i <= range.r1 ? range : null
    const on = sel.isSelected(i)
    const act = active.r === i ? active.c : -1
    frozen[slot] = (
      <FrozenPart key={slot} id={`${ids}-${i}`} i={i} row={row} top={top} gc={cols[0]} left={lefts[0]} names={store.names} selected={on}
        hover={hover === i} openShown={touch || hover === i} focusSlot={i === sel.focus} inRange={!!inRange && inRange.c0 === 0} active={act === 0} sel={sel} open={open} />
    )
    rest[slot] = (
      <RestPart key={slot} id={`${ids}-${i}-r`} i={i} row={row} top={HEAD_H + top} cols={cols} lefts={lefts} c0={c0} c1={c1} names={store.names}
        width={fullW} selected={on} hover={hover === i} range={inRange} active={act} />
    )
  }
  // The row after the last: a new row is typed there.
  const addAt = flat.count
  const newShown = canAdd && addAt >= first && addAt <= last + 1
  const newActive = (c: number) => (active.r === total && active.c === c ? ' active' : '')
  return (
    <>
      <div className="tg-frozen" style={{ width: frozenW, height: linesH }}>
        <div className="tg-line" style={{ left: NUM_W - 1, top: 0, height: linesH }} />
        <div className="tg-line dark" style={{ left: frozenW - 1, top: 0, height: linesH }} />
        {frozen}
        {newShown && (
          <div className="tg-row tg-new" role="row" aria-owns={`${ids}-new-r`} data-r={total} style={{ top: addAt * ROW_H, width: frozenW }}>
            <div className="tg-num"><Icon name="plus" size={16} /></div>
            {cols[0] && <div role="gridcell" className={`tg-c${newActive(0)}`} data-c={0}
              style={{ left: lefts[0], width: cols[0].width }} aria-label="New row" />}
          </div>
        )}
        {editorFrozen && editor}
      </div>
      {/* The column lines, one element a shown column for the whole
          height (the row lines are the body's background), under the
          rows: a chosen cell's ring and a selected row's tint lie over them. */}
      {cols.map((gc, c) => c >= c0 && c < c1 && <div key={gc.key} className="tg-line" style={{ left: lefts[c + 1] - 1, height: linesH }} />)}
      {rest}
      {newShown && (
        <div className="tg-rest tg-new" id={`${ids}-new-r`} role="none" data-r={total} style={{ top: HEAD_H + addAt * ROW_H, width: fullW }}>
          {cols.map((gc, c) => c >= c0 && c < c1 && (
            <div key={gc.key} role="gridcell" className={`tg-c${newActive(c)}`} data-c={c} style={{ left: lefts[c], width: gc.width }} />
          ))}
        </div>
      )}
      {!editorFrozen && editor}
    </>
  )
})

// makerName is who made or last changed a row, by name, for the built-in
// Created by and Modified by (undefined for any other column). A maker
// whose account is gone is named as kept with the row: a form's answer
// keeps who answered (createdByName); otherwise nobody is named.
export function makerName(row: Row, gc: GridCol, names: Names): string | undefined {
  // The built-ins ending in _by are exactly Created by and Modified by.
  if (!gc.builtin || !gc.key.endsWith('_by')) return undefined
  const id = valueOf(row, gc)
  return id ? names.people[String(id)] ?? '' : gc.key === 'created_by' && row.createdByName || ''
}

// valueOf is a row's value of a shown column, built-ins included.
export function valueOf(row: Row, gc: GridCol): unknown {
  switch (gc.key) {
    case 'id': return gc.builtin ? row.id : row.data[gc.key]
    case 'created': return gc.builtin ? row.created : row.data[gc.key]
    case 'modified': return gc.builtin ? row.modified : row.data[gc.key]
    case 'created_by': return gc.builtin ? row.createdBy : row.data[gc.key]
    case 'modified_by': return gc.builtin ? row.modifiedBy : row.data[gc.key]
  }
  return row.data[gc.key]
}

// groupValue is a group's value (as the server names it, text) as the
// column's value, for showing it as the cells do.
function groupValue(gc: GridCol, v: string | null): unknown {
  if (v === null) return null
  switch (gc.kind) {
    case 'number': case 'currency': case 'rating': case 'lookup': case 'person': return Number(v)
    case 'boolean': return v === 'true'
    // Grouped by the first choice.
    case 'multichoice': return [v]
  }
  return v
}

const fnName: Record<string, string> = { count: 'Count', sum: 'Sum', avg: 'Average', min: 'Least', max: 'Most', filled: 'Filled' }

function SummaryText({ gc, fn, summary, names }: { gc: GridCol; fn?: string; summary: Summary | null; names: Names }) {
  if (!fn) return null
  const v = summary?.values?.[gc.key]
  const shown = v === undefined || v === null ? '' : fn === 'count' || fn === 'filled' ? new Intl.NumberFormat().format(v as number)
    : formatValue(gc.col, fn === 'avg' ? Math.round((v as number) * 100) / 100 : gc.kind === 'boolean' ? v === 'true' : v, names)
  return <><span className="muted">{fnName[fn]}</span> {shown}</>
}

const HeaderCell = memo(function HeaderCell({ gc, left, frozen, onWidth, onMenu }: {
  gc: GridCol; left: number; frozen: boolean; onWidth: (key: string, w: number) => void; onMenu: (c: GridCol, x: number, y: number) => void
}) {
  const [w, setW] = useState<number | null>(null)
  const startResize = (e: ReactPointerEvent<HTMLSpanElement>) => {
    e.preventDefault()
    e.stopPropagation()
    const x0 = e.clientX, w0 = gc.width
    const el = e.currentTarget
    el.setPointerCapture(e.pointerId)
    const moveTo = (ev: PointerEvent) => setW(Math.max(60, Math.min(800, w0 + ev.clientX - x0)))
    const up = (ev: PointerEvent) => {
      el.removeEventListener('pointermove', moveTo)
      el.removeEventListener('pointerup', up)
      setW(null)
      onWidth(gc.key, Math.max(60, Math.min(800, w0 + ev.clientX - x0)))
    }
    el.addEventListener('pointermove', moveTo)
    el.addEventListener('pointerup', up)
  }
  const style: CSSProperties = { left, width: w ?? gc.width }
  return (
    <div className={`tg-hc${frozen ? ' frozen' : ''}`} role="columnheader" style={style}>
      <button type="button" className="tg-hb" onClick={(e) => onMenu(gc, e.clientX, e.clientY)} aria-haspopup="menu">
        <span className="tg-ht">{gc.title}</span><Icon name="chevronDown" size={16} />
      </button>
      <span className="tg-resize" role="separator" aria-orientation="vertical" aria-label={`Width of ${gc.title}`} onPointerDown={startResize} />
    </div>
  )
})

// A row is drawn in two parts. FrozenPart, in the frozen pane, is the
// row itself to a screen reader (role row, aria-owns the rest): its
// number slot (the selection's box over the number, marks, Open) and the
// first column's cell. RestPart holds the other cells in view. Both are
// memoised on plain values: a scroll frame draws only the slots whose
// row changed.
type FrozenProps = {
  id: string; i: number; row: Row | undefined; top: number; gc: GridCol | undefined; left: number; names: Names
  selected: boolean; hover: boolean; openShown: boolean; focusSlot: boolean; inRange: boolean; active: boolean; sel: SelectionApi<number>; open: (i: number) => void
}

const FrozenPart = memo(function FrozenPart({ id, i, row, top, gc, left, names, selected, hover, openShown, focusSlot, inRange, active, sel, open }: FrozenProps) {
  const label = row ? String(row.data.title ?? `Row ${i + 1}`) : `Row ${i + 1}`
  return (
    <div className={`tg-row${selected ? ' selected' : ''}${hover ? ' hover' : ''}`} role="row" aria-rowindex={i + 2} aria-owns={`${id}-r`} data-r={i} style={{ top }}>
      <div className="tg-num" role="rowheader" {...sel.rowProps(i)} tabIndex={focusSlot ? 0 : -1}>
        <span className="tg-n">{i + 1}</span>
        <SelectMark on={selected} tab={false} label={label} onPick={(shift) => (shift ? sel.extendTo(i) : sel.toggle(i))} />
        {row && (row.unique || row.approval === 'pending' || row.approval === 'draft' || row.approval === 'rejected') && <RowMarks row={row} />}
        {/* Text, not an icon element: one light node a row, as rows stream past. */}
        {row && openShown && <button type="button" className="tg-open" aria-label={`Open ${label}`} title="Open" onClick={() => open(i)}><span aria-hidden>⤢</span></button>}
      </div>
      {gc && gridCell(gc, 0, left, row, names, inRange, active)}
    </div>
  )
})

type RestProps = {
  id: string; i: number; row: Row | undefined; top: number; cols: GridCol[]; lefts: number[]; c0: number; c1: number; names: Names; width: number
  selected: boolean; hover: boolean; range: { c0: number; c1: number } | null; active: number
}

const RestPart = memo(function RestPart({ id, i, row, top, cols, lefts, c0, c1, names, width, selected, hover, range, active }: RestProps) {
  const cells: ReactElement[] = []
  for (let c = c0; c < c1; c++) {
    const gc = cols[c]
    cells.push(gridCell(gc, c, lefts[c], row, names, !!range && c >= range.c0 && c <= range.c1, active === c))
  }
  return <div id={id} className={`tg-rest${selected ? ' selected' : ''}${hover ? ' hover' : ''}`} role="none" data-r={i} style={{ top, width }}>{cells}</div>
})

// A cell's content and whether it may run past the cell. Cells paint
// only their content (the grid's lines are drawn once, under them), so a
// cell is clipped (and cut with an ellipsis) only when its content could
// be wider than it: a clip per cell is a paint chunk per cell, which the
// compositor then walks every frame (docs/performance.md, "The grid's
// scroll").
type CellView = { node: ReactNode; cut: boolean }

// Widths are guessed from the text's length, generously: 9 px a Latin
// letter, 16 a wide one (CJK, emoji) at the grid's 14 px; a guess over
// the room clips, so a wrong guess only costs an unneeded clip.
function wider(text: string, room: number) {
  if (text.length * 9 <= room) return false
  let w = 0
  for (const ch of text) w += ch.charCodeAt(0) < 0x2e80 ? 9 : 16
  return w > room
}

function cellView(gc: GridCol, row: Row, names: Names): CellView {
  const v = valueOf(row, gc)
  const room = gc.width - 16
  if (gc.kind === 'boolean') return { node: <span className={`tg-check${v ? ' on' : ''}`} aria-label={v ? 'Yes' : 'No'}>{v ? <Icon name="check" size={16} /> : null}</span>, cut: false }
  if (gc.kind === 'choice' && v) return { node: <span className="tg-chip" data-colour={colourOf(gc.col, String(v))}>{String(v)}</span>, cut: wider(String(v), room - 20) }
  if (gc.kind === 'multichoice' && Array.isArray(v)) {
    const xs = v as string[]
    return { node: <>{xs.map((x) => <span key={x} className="tg-chip" data-colour={colourOf(gc.col, x)}>{x}</span>)}</>, cut: wider(xs.join(''), room - 20 * xs.length) }
  }
  const text = makerName(row, gc, names) ?? formatValue(gc.builtin ? { kind: gc.key === 'id' ? 'number' : 'datetime', settings: {}, key: gc.key } : gc.col, v, names)
  return { node: text, cut: wider(text, room) }
}

// gridCell is one cell of a drawn row: its column, kind, place in the
// chosen block and whether it is the active cell. A plain function, not a
// component: its row part is the memoised unit, and a component per cell
// would add a hundred React nodes to each fast scroll frame.
function gridCell(gc: GridCol, c: number, left: number, row: Row | undefined, names: Names, inside: boolean, active: boolean) {
  const view = row ? cellView(gc, row, names) : { node: <span className="tg-wait" />, cut: false }
  return (
    <div key={gc.key} role="gridcell" data-c={c} aria-selected={inside}
      className={`tg-c k-${gc.kind}${view.cut ? ' cut' : ''}${inside ? ' in' : ''}${active ? ' active' : ''}`} style={{ left, width: gc.width }}>
      {view.node}
    </div>
  )
}

// The kinds typed straight into the cell; the others open a small form
// under it (several choices, people, a note, a lookup, a rating).
const inline = new Set(['text', 'number', 'currency', 'url', 'email', 'phone', 'date', 'datetime', 'choice'])

function CellEditor({ gc, row, text, names, style, leave, done, cancel }: {
  gc: GridCol; row?: Row; text?: string; names: Names; style: CSSProperties
  /** Set to what saves the value as it stands, for the grid to call. */
  leave: RefObject<() => void>
  done: (v: unknown, go?: 'down' | 'right' | 'left') => void; cancel: () => void
}) {
  const current = row?.data[gc.key]
  const [draft, setDraft] = useState<unknown>(current)
  const [raw, setRaw] = useState(() => (text !== undefined ? text : current === undefined || current === null ? '' : String(current)))
  const box = useRef<HTMLDivElement>(null)
  // A choice is found by what was typed so far, and a date typed is read as
  // text: their own fields would miss the key that opened them, and make
  // another choice or date of the rest.
  const typed = useRef('')
  const seek = (t: string) => {
    typed.current = t = t.trimStart()
    const all = gc.col.settings?.choices ?? [], low = t.toLowerCase()
    setDraft(t && (all.find((c) => c.toLowerCase() === low) ?? all.find((c) => c.toLowerCase().startsWith(low))) || current)
  }
  // Whether the choice shown was reached with the keyboard.
  const stepped = useRef(true)
  const dated = gc.kind === 'date' || gc.kind === 'datetime'
  const asText = !dated || text !== undefined
  useEffect(() => {
    const el = box.current?.querySelector<HTMLInputElement>('input[type=radio]:checked') ?? box.current?.querySelector<HTMLInputElement>('input, select, textarea')
    el?.focus()
    if (text === undefined) return
    if (gc.kind === 'choice') seek(text)
    else if (gc.kind === 'note') el?.select()
    else if (el?.type === 'text') el.setSelectionRange(el.value.length, el.value.length)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [text])
  // Tab or Enter saves, and the input's blur as it goes would save again:
  // once only.
  const finished = useRef(false)
  const finish = (go?: 'down' | 'right' | 'left', value = draft) => {
    if (finished.current) return
    finished.current = true
    if (dated && asText) {
      const read = (m: NonNullable<typeof more>) => {
        const d = m.typedDate(gc.col, raw)
        if (d === undefined) toast(`Not a date: ${raw}`)
        done(d, go)
      }
      if (more) read(more)
      else late().then(read, () => { toast('Not saved'); cancel() })
      return
    }
    if (gc.kind === 'text' || gc.kind === 'url' || gc.kind === 'email' || gc.kind === 'phone') return done(raw.trim() === '' ? null : raw, go)
    if (gc.kind === 'number' || gc.kind === 'currency') {
      const n = raw.trim() === '' ? null : readNumber(raw)
      if (n === undefined) toast(`Not a number: ${raw}`)
      return done(n, go)
    }
    done(value === '' ? null : value, go)
  }
  useLayoutEffect(() => { leave.current = finish })
  const keys = (e: KeyboardEvent) => {
    if (e.key === 'Escape') { e.preventDefault(); e.stopPropagation(); finished.current = true; return cancel() }
    const on = e.target as HTMLElement
    // In a small form Enter presses the button it is on, and Tab goes
    // through several choices or the people found, to Done.
    if (e.key === 'Enter' && gc.kind !== 'note' && !on.closest('button')) { e.preventDefault(); return finish('down') }
    if (e.key === 'Tab' && (!['multichoice', 'person'].includes(gc.kind) || (!e.shiftKey && on.matches('.actions > :last-child')))) { e.preventDefault(); return finish(e.shiftKey ? 'left' : 'right') }
  }
  if (inline.has(gc.kind)) {
    let input: ReactElement
    if (gc.kind === 'choice') {
      input = (
        <select value={(draft as string) ?? ''} aria-label={gc.title} onBlur={() => finish()}
          // One picked with the mouse is saved at once, one reached with the
          // arrows when the cell is left.
          onPointerDown={() => { stepped.current = false }}
          onChange={(e) => {
            typed.current = ''
            if (stepped.current) setDraft(e.target.value || null)
            else finish(undefined, e.target.value || null)
          }}
          onKeyDown={(e) => {
            stepped.current = true
            const t = typed.current
            if (e.key === 'Backspace' ? t : e.key.length === 1 && (t || e.key !== ' ') && !e.ctrlKey && !e.metaKey && !e.altKey) {
              e.preventDefault()
              return seek(e.key === 'Backspace' ? t.slice(0, -1) : t + e.key)
            }
            keys(e)
          }}>
          <option value="">None</option>
          {(gc.col.settings?.choices ?? []).map((c) => <option key={c}>{c}</option>)}
        </select>
      )
    } else {
      const type = asText ? 'text' : gc.kind === 'date' ? 'date' : 'datetime-local'
      const value = asText ? raw : gc.kind === 'date' ? (draft as string) ?? '' : toLocal(draft)
      input = (
        <input type={type} value={value} aria-label={gc.title} inputMode={gc.kind === 'number' || gc.kind === 'currency' ? 'decimal' : undefined}
          onChange={(e) => {
            if (asText) setRaw(e.target.value)
            else if (gc.kind === 'date') setDraft(e.target.value || null)
            else setDraft(e.target.value ? new Date(e.target.value).toISOString() : null)
          }} onKeyDown={keys} onBlur={() => finish()} />
      )
    }
    return <div className="tg-editor" ref={box} style={style}>{input}</div>
  }
  // A small form under the cell.
  return (
    <div className="tg-editor tg-pop" ref={box} role="dialog" aria-label={gc.title} data-surface="popover" style={style} onKeyDown={keys}>
      <div className="stack">
        <ValueInput col={gc.col} value={draft} names={names} onChange={(v) => {
          setDraft(v)
          // The one person picked takes the field's place: on to Done.
          if (gc.kind === 'person' && !gc.col.settings?.multiple) box.current?.querySelector<HTMLElement>('.actions > :last-child')?.focus()
        }} />
        <div className="actions">
          <Button kind="ghost" type="button" onClick={cancel}>Cancel</Button>
          <Button kind="primary" type="button" onClick={() => finish()}>Done</Button>
        </div>
      </div>
    </div>
  )
}
