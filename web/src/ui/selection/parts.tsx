// The visible parts of selection: the box on each row and the bar with
// the actions. Every list uses these two, so selecting looks and sounds
// the same in Files, Photos, Mail, Notes and Sites.
import { useState, type ReactNode } from 'react'
import { useMedia } from '../../lib/media'
import { type IconName } from '../icons'
import { RowMenu } from '../rowmenu'
import { IconButton } from '../ui'
import type { SelectionApi } from './useSelection'
import './selection.css'

/** An action on the selection; each list passes its own. */
export type BarAction = { label: string; icon: IconName; run: () => void; danger?: boolean; hidden?: boolean }

/**
 * SelectMark is a row's box, drawn from plain values so a memoised row
 * (Photos' tiles) is not drawn again for a handler's sake. It is a real
 * checkbox, so a screen reader names and reaches it on every row ("Select
 * report.pdf"); it is hidden only to the eye (transparent, never
 * display:none) until the row is hovered, focused or the list is
 * selecting. In the focused row it is in the tab order; elsewhere the
 * row's own keys (Space) do the same. `round` is the check on a grid
 * tile's corner; the list's CSS places it. The drawn box and its tick are
 * the box's own ::before and ::after (selection.css): two elements per row
 * fewer, which a long list streaming past feels (docs/performance.md,
 * "The grid's scroll").
 */
export function SelectMark({ on, tab, label, round, className, onPick }: {
  on: boolean; tab: boolean; label: string; round?: boolean; className?: string; onPick: (shift: boolean) => void
}) {
  return (
    <span className={`sel-box${round ? ' round' : ''}${on ? ' on' : ''}${className ? ' ' + className : ''}`}>
      <input type="checkbox" className="sel-input" aria-label={`Select ${label}`} checked={on} tabIndex={tab ? 0 : -1}
        onChange={() => {}} onClick={(e) => { e.stopPropagation(); onPick(e.shiftKey) }} />
    </span>
  )
}

/** SelectBox is row i's box in a list that uses useSelection. */
export function SelectBox<K>({ sel, i, label, round, className }: { sel: SelectionApi<K>; i: number; label: string; round?: boolean; className?: string }) {
  return <SelectMark on={sel.isSelected(i)} tab={i === sel.focus} label={label} round={round} className={className}
    onPick={(shift) => (shift ? sel.extendTo(i) : sel.toggle(i))} />
}

/** Whether the bar sits at the foot of the screen (a phone), where a thumb reaches it. */
export const useBarAtFoot = () => useMedia('(max-width: 720px)')

// On a phone the actions share one row under the count; the rest go in a
// menu so nothing wraps or shrinks below 44 px.
const PHONE_ACTIONS = 5

/**
 * SelectionBar is the toolbar while a list is selecting: Done, the count,
 * Select all and the list's actions. On a computer it takes the place of
 * the list's own top row (the list leaves that row out while selecting);
 * on a phone it floats at the foot, clear of the home indicator and the
 * keyboard. It is always mounted, because the polite status inside it is
 * what tells a screen reader "3 selected": a live region must be in the
 * page before its text changes.
 */
export function SelectionBar<K>({ sel, actions, label, noun }: { sel: SelectionApi<K>; actions: BarAction[]; label: string; noun?: (n: number) => string }) {
  const foot = useBarAtFoot()
  const [more, setMore] = useState<{ x: number; y: number } | null>(null)
  const shown = actions.filter((a) => !a.hidden)
  const split = foot && shown.length > PHONE_ACTIONS
  const direct = split ? shown.slice(0, PHONE_ACTIONS - 1) : shown
  const rest = split ? shown.slice(PHONE_ACTIONS - 1) : []
  const count = noun ? noun(sel.size) : `${sel.size} selected`
  return (
    <>
      <div className="sr-only" role="status" aria-live="polite">{sel.selecting ? count : ''}</div>
      {sel.selecting && (
        <div className={`selbar${foot ? ' foot' : ''}`} role="toolbar" aria-label={label}>
          <div className="selbar-head">
            <IconButton icon="x" label="Done" onClick={sel.clear} />
            <span className="selbar-count" aria-hidden>{count}</span>
            <IconButton icon="selectAll" label="Select all" aria-pressed={sel.allSelected} onClick={sel.allSelected ? () => sel.setKeys([]) : sel.selectAll} />
          </div>
          <div className="selbar-actions">
            {direct.map((a) => <IconButton key={a.label} icon={a.icon} label={a.label} className={`icon-btn${a.danger ? ' danger' : ''}`} disabled={sel.size === 0} onClick={a.run} />)}
            {rest.length > 0 && <IconButton icon="more" label="More actions" disabled={sel.size === 0}
              onClick={(e) => { const r = e.currentTarget.getBoundingClientRect(); setMore({ x: r.right - 220, y: r.top - 8 - 44 * rest.length }) }} />}
          </div>
          {more && <RowMenu at={more} actions={rest} close={() => setMore(null)} />}
        </div>
      )}
    </>
  )
}

/**
 * NameLink is a row's name as a real link to the item's own address, so
 * the browser's ways of opening a link elsewhere work on it: Ctrl or
 * Cmd-click (the list lets those through: useSelection), a middle click
 * and the link menu where the list has no menu of its own. It does not
 * drag: a drag from the name moves the row, as before. A plain click opens the item in the page (open), as the row does; the
 * row's own click is not run as well. The row, not the name, is the stop
 * in the tab order.
 */
export function NameLink({ href, open, className, children }: { href: string; open: () => void; className?: string; children: ReactNode }) {
  return (
    <a href={href} className={className} tabIndex={-1} draggable={false} data-name-link=""
      onClick={(e) => {
        e.stopPropagation()
        if (e.button !== 0 || e.ctrlKey || e.metaKey || e.shiftKey || e.altKey) return
        e.preventDefault()
        open()
      }}>{children}</a>
  )
}
