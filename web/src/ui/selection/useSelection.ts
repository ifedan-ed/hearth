// useSelection: the one way a list selects rows for bulk actions, as
// Google Drive and OneDrive do (docs/design.md, "Selecting"):
//
// - With a mouse, no boxes until a row is hovered; once anything is
//   selected every row shows its box. The box (where the row's icon is)
//   selects; Ctrl or Cmd-click toggles; Shift-click selects from the
//   anchor; Ctrl/Cmd+A selects all; Escape clears. A plain click still
//   opens the row. Ctrl or Cmd-click on the row's name, when that name is
//   a link to the item's own address (marked data-name-link), is the
//   browser's own: the item opens in a new tab, as any link does.
// - On a touch screen, press and hold (500 ms, 10 px of play) starts
//   selecting, with a short vibration where the browser has one; taps
//   then add and remove rows; Done, Escape or Back leaves.
// - The keyboard: arrows move the focus (always drawn), Space toggles,
//   Shift with an arrow extends, Enter opens.
//
// The state is the pure model (model.ts) over the list's keys, so ranges
// and "all" reach rows a virtualised list has not drawn. Pointer and key
// handling is delegated to the list element (listProps): rows carry only
// plain values (rowProps), so a memoised row is not drawn again because a
// handler changed, and a list of thousands has one set of listeners.
import { useCallback, useEffect, useMemo, useRef, useState, type FocusEvent, type KeyboardEvent, type MouseEvent, type PointerEvent, type RefObject } from 'react'
import { useBackCloses } from '../../lib/viewport'
import { HOLD_MS, SLOP } from '../hold'
import * as M from './model'

export type ListSource<K> = M.ListSource<K>

type ArrowKey = 'ArrowUp' | 'ArrowDown' | 'ArrowLeft' | 'ArrowRight'

export type SelectionOptions<K> = {
  source: M.ListSource<K>
  /** Changes when the rows change; keys that left are dropped then. */
  version: unknown
  /** Clears selection and focus when it changes (another folder or view). */
  reset?: unknown
  /** Opens row i (Enter). A click's opening stays the list's own. */
  open?: (i: number) => void
  /** Cards across, for a grid's up and down arrows (1 for a list). */
  columns?: number
  /** Where an arrow goes from row i, for a layout that is not a plain grid (Photos' justified rows). */
  step?: (i: number, key: ArrowKey) => number
  /** Brings row i into view (a virtualised list draws it then). */
  reveal?: (i: number) => void
  /** The page on screen, when the list is shown by pages (ui/pager, useRows):
   *  the source is the whole list, so Select all and Shift go over it all,
   *  and turn shows the page of row i. */
  paged?: { first: number; size: number; turn: (i: number) => void }
  /**
   * A picker (choosing files in a dialog): always selecting, and a click
   * toggles. Rows that are not choosable (folders) carry no index.
   */
  pick?: boolean
  /** A phone's Back, before it ends the selection: true when it led elsewhere. */
  back?: () => boolean
  /** The list's own keys (Files: Delete, F2), given the focused row. Return true when handled. */
  keys?: (e: KeyboardEvent, focus: number) => boolean | void
}


// What the last pointer was, for the whole page: a tap while selecting
// toggles, a click with a mouse opens. Shared, because every list sees the
// same person.
let lastPointer = 'mouse'

// Keys typed anywhere but the list are not the list's: fields, the viewers
// and editors drawn over it (role="dialog", not only <dialog>), editable
// text, menus.
const fieldSelector = 'input:not(.sel-input), textarea, select, [contenteditable], dialog, [role="dialog"], [role=menu], .rowmenu'

function rowOf(target: EventTarget | null, list: HTMLElement | null): { el: HTMLElement; i: number } | null {
  const el = (target as Element | null)?.closest?.('[data-sel-index]') as HTMLElement | null
  if (!el || !list?.contains(el)) return null
  return { el, i: Number(el.dataset.selIndex) }
}

export function useSelection<K>(opts: SelectionOptions<K>) {
  const { source, version, reset, pick = false } = opts
  const [state, setState] = useState<M.Selection<K>>(() => (pick ? M.enter(M.empty<K>()) : M.empty<K>()))
  const [at, setFocus] = useState(0)
  // On another page than the row last used, Tab enters at the first row.
  const { paged } = opts
  const focus = paged && (at < paged.first || at >= paged.first + paged.size) ? paged.first : at
  const listRef = useRef<HTMLElement | null>(null)
  // The latest options, for handlers that must not change identity.
  const live = useRef(opts)
  live.current = opts
  const stateRef = useRef(state)
  stateRef.current = state

  // Rows that left the list leave the selection. The row with the focus
  // may stand elsewhere now: keys go on being about it.
  useEffect(() => {
    setState((s) => M.prune(s, live.current.source))
    const row = rowOf(document.activeElement, listRef.current)
    setFocus((f) => row?.i ?? Math.max(0, Math.min(f, live.current.source.count - 1)))
  }, [version])
  // Another folder or view: start again.
  const first = useRef(true)
  useEffect(() => {
    if (first.current) { first.current = false; return }
    setState(pick ? M.enter(M.empty<K>()) : M.empty<K>())
    setFocus(0)
  }, [reset])

  const keyAt = (i: number) => live.current.source.keyAt(i)
  const toggle = useCallback((i: number) => {
    const k = keyAt(i)
    if (k !== undefined) setState((s) => M.toggle(s, k))
    setFocus(i)
  }, [])
  // grow selects rows a to b. Where some are still to be fetched, the rows
  // held are selected at once and the others when they have come, unless
  // the selection was changed meanwhile.
  const grow = useCallback((a: number, b: number, change: (s: M.Selection<K>) => M.Selection<K>) => {
    const more = live.current.source.fetch?.(a, b)
    if (!more) return setState(change)
    const next = change(stateRef.current)
    stateRef.current = next
    setState(next)
    more.then(() => setState((s) => (s === next ? change(s) : s)), () => { /* the list says so; what is selected shows */ })
  }, [])
  const extendTo = useCallback((i: number) => {
    const src = live.current.source
    const k = src.keyAt(i)
    const { anchor } = stateRef.current
    const from = anchor === null ? i : src.indexOf(anchor)
    grow(Math.min(from < 0 ? i : from, i), Math.max(from, i), (s) => {
      const now = live.current.source
      const to = k === undefined ? i : now.indexOf(k)
      return to < 0 ? s : M.extend(s, now, to)
    })
    setFocus(i)
  }, [grow])
  const selectAll = useCallback(() => grow(0, live.current.source.count - 1, (s) => M.all(s, live.current.source)), [grow])
  const clear = useCallback(() => setState(live.current.pick ? M.enter(M.empty<K>()) : M.clear<K>()), [])
  const enter = useCallback(() => setState((s) => M.enter(s)), [])
  const setKeys = useCallback((keys: K[]) => setState((s) => ({ ...s, keys: new Set(keys), base: new Set(keys) })), [])
  const setMany = useCallback((keys: K[], on: boolean) => setState((s) => M.many(s, keys, on)), [])

  const selecting = M.selecting(state)
  // Back leaves selection first on a phone, as it closes overlays
  // (lib/viewport); not in a picker, whose dialog back closes.
  useBackCloses(selecting && !pick, () => { if (!live.current.back?.()) clear() })

  // focusRow moves the keyboard focus to row i, drawing it first. Rows may
  // come in above it meanwhile: the focus goes to the row meant, wherever
  // it is by then.
  const focusRow = useCallback((at: number) => {
    const k = keyAt(at)
    setFocus(at)
    live.current.reveal?.(at)
    live.current.paged?.turn(at)
    const put = (tries: number) => {
      const i = k === undefined ? at : live.current.source.indexOf(k)
      if (i !== at) setFocus(i < 0 ? 0 : i)
      // A list drawn twice (a table on a computer, cards on a phone) has
      // the row twice: the one on screen takes the focus.
      const el = [...(listRef.current?.querySelectorAll<HTMLElement>(`[data-sel-index="${i}"]`) ?? [])].find((r) => r.getClientRects().length > 0)
      if (el) el.focus({ preventScroll: !!live.current.reveal })
      else if (tries > 0) requestAnimationFrame(() => put(tries - 1))
    }
    requestAnimationFrame(() => put(3))
  }, [])

  // The press being held on a touch screen.
  const press = useRef<{ timer: number; x: number; y: number; i: number; off: () => void } | null>(null)
  // A hold just selected: the click that follows the finger lifting is not a tap.
  const held = useRef(false)
  const endPress = () => {
    if (!press.current) return
    clearTimeout(press.current.timer)
    press.current.off()
    press.current = null
  }

  const onPointerDownCapture = useCallback((e: PointerEvent) => {
    lastPointer = e.pointerType
    held.current = false
    endPress()
    if (e.pointerType !== 'touch' || live.current.pick) return
    const row = rowOf(e.target, listRef.current)
    if (!row) return
    // A scroll that starts during the hold cancels it (the browser also
    // sends pointercancel when it takes the touch for scrolling).
    const onScroll = () => endPress()
    addEventListener('scroll', onScroll, { capture: true, passive: true })
    const timer = window.setTimeout(() => {
      endPress()
      held.current = true
      const k = keyAt(row.i)
      if (k === undefined) return
      setState((s) => (M.selecting(s) ? M.toggle(s, k) : M.add(s, k)))
      setFocus(row.i)
      // A light tick where there is one (Android); iOS Safari has no
      // vibration for the web.
      navigator.vibrate?.(15)
    }, HOLD_MS)
    press.current = { timer, x: e.clientX, y: e.clientY, i: row.i, off: () => removeEventListener('scroll', onScroll, { capture: true }) }
  }, [])
  const onPointerMoveCapture = useCallback((e: PointerEvent) => {
    const p = press.current
    if (p && Math.hypot(e.clientX - p.x, e.clientY - p.y) > SLOP) endPress()
  }, [])
  const onPointerUpCapture = useCallback(() => endPress(), [])

  const onClickCapture = useCallback((e: MouseEvent) => {
    const row = rowOf(e.target, listRef.current)
    if (!row) return
    const stop = () => { e.preventDefault(); e.stopPropagation() }
    if (held.current) { held.current = false; return stop() }
    // The box handles its own click.
    if ((e.target as Element).closest('.sel-box')) return
    const s = stateRef.current
    // Ctrl or Cmd on the name's link: the browser opens the address in a
    // new tab (nothing prevented); the row's own click must not open it
    // here as well, and the selection stays as it was.
    if ((e.ctrlKey || e.metaKey) && !e.shiftKey && (e.target as Element).closest('[data-name-link]')?.closest('a[href]')) { e.stopPropagation(); return }
    if (e.shiftKey) { stop(); return extendTo(row.i) }
    if (e.ctrlKey || e.metaKey) { stop(); return toggle(row.i) }
    if (live.current.pick || s.explicit || (M.selecting(s) && lastPointer === 'touch')) { stop(); return toggle(row.i) }
    setFocus(row.i)
  }, [])

  // A long press on Android opens the browser's menu, and a long press on
  // a link or picture in iOS its callout: neither on a list row, which a
  // hold selects. A right click with a mouse keeps the list's own menu.
  const onContextMenuCapture = useCallback((e: MouseEvent) => {
    if (lastPointer !== 'touch' || !rowOf(e.target, listRef.current)) return
    e.preventDefault()
    e.stopPropagation()
  }, [])

  const onFocusCapture = useCallback((e: FocusEvent) => {
    const row = rowOf(e.target, listRef.current)
    if (row) setFocus(row.i)
  }, [])

  const onKeyDown = useCallback((e: KeyboardEvent) => {
    // The first element of the event's path: an editor in a shadow root
    // (the Typst source) shows the page only its host, and Backspace there
    // once deleted the selected files.
    const t = (e.nativeEvent.composedPath()[0] ?? e.target) as HTMLElement
    // A dialog the list itself is in (a picker) is not over it.
    const over = t.closest?.(fieldSelector)
    if (over && !over.contains(listRef.current)) return
    const o = live.current
    const n = o.source.count
    if (!n) return
    const cur = Math.max(0, Math.min(focus, n - 1))
    const onRow = t.hasAttribute('data-sel-index')
    const cols = o.columns ?? 1
    const go = (to: number) => {
      e.preventDefault()
      to = Math.max(0, Math.min(n - 1, to))
      if (e.shiftKey) {
        // Shift from a row with no anchor yet anchors where the focus was.
        const { anchor } = stateRef.current
        const from = anchor === null ? -1 : o.source.indexOf(anchor)
        const k = o.source.keyAt(cur)
        const a = from < 0 ? cur : from
        grow(Math.min(a, to), Math.max(a, to), (s) => M.extend(from >= 0 || k === undefined ? s : { ...s, anchor: k, base: s.keys }, o.source, to))
      }
      focusRow(to)
    }
    const arrow = (key: ArrowKey) => (o.step ? o.step(cur, key) : key === 'ArrowLeft' ? cur - 1 : key === 'ArrowRight' ? cur + 1 : key === 'ArrowUp' ? cur - cols : cur + cols)
    // With Alt, Ctrl or Cmd an arrow is the browser's (Back), or the list's own.
    if (!(e.key.startsWith('Arrow') && (e.altKey || e.ctrlKey || e.metaKey))) switch (e.key) {
      case 'ArrowDown': case 'ArrowUp': return go(arrow(e.key))
      case 'ArrowLeft': case 'ArrowRight': if (cols > 1 || o.step) return go(arrow(e.key)); break
      case 'Home': return go(0)
      case 'End': return go(n - 1)
      case ' ':
        if (!onRow) break
        e.preventDefault()
        return toggle(cur)
      case 'Enter':
        if (!onRow || !o.open) break
        e.preventDefault()
        return o.open(cur)
      case 'a': case 'A':
        if (!(e.ctrlKey || e.metaKey)) break
        e.preventDefault()
        return selectAll()
      case 'Escape':
        if (!M.selecting(stateRef.current) || o.pick) break
        e.preventDefault()
        e.stopPropagation()
        return clear()
    }
    if (o.keys?.(e, cur)) e.preventDefault()
  }, [focus, grow])

  const setList = useCallback((el: HTMLElement | null) => { listRef.current = el }, [])
  const has = useCallback((k: K) => state.keys.has(k), [state])

  return useMemo(() => ({
    state,
    keys: state.keys,
    size: state.keys.size,
    selecting,
    /** Entered from the list's Select: a click toggles. */
    explicit: state.explicit,
    focus,
    has,
    isSelected: (i: number) => { const k = source.keyAt(i); return k !== undefined && state.keys.has(k) },
    toggle, extendTo, selectAll, clear, enter, setKeys, setMany,
    /** Moves the keyboard focus to row i, drawing it first (a link that names a row: Files' ?select=). */
    focusRow,
    /** The selected keys in the list's order. */
    selected: () => M.ordered(state, live.current.source),
    /** Whether everything the list has is selected. */
    allSelected: source.count > 0 && state.keys.size >= source.count,
    /** Pointer, click and focus handling, and the list's selection state, for the list element. */
    listProps: {
      ref: setList,
      'data-sel-list': '',
      'aria-multiselectable': true as const,
      'data-selecting': selecting || undefined,
      onPointerDownCapture, onPointerMoveCapture, onPointerUpCapture, onPointerCancelCapture: onPointerUpCapture,
      onClickCapture, onContextMenuCapture, onFocusCapture,
      onKeyDown,
    },
    /** Just the keys, for a list whose keys are taken on a wider element (Files' whole screen). */
    onKeyDown,
    /** A row's index, state and place in the tab order. */
    rowProps: (i: number) => ({ 'data-sel-index': i, 'aria-selected': (() => { const k = source.keyAt(i); return k !== undefined && state.keys.has(k) })(), tabIndex: i === focus ? 0 : -1 }),
    listRef: listRef as RefObject<HTMLElement | null>,
  }), [state, focus, source, selecting, has, onKeyDown])
}

export type SelectionApi<K> = ReturnType<typeof useSelection<K>>

/** Whether the last pointer was a finger (a list's own tap may differ then). */
export const touchLast = () => lastPointer === 'touch'
