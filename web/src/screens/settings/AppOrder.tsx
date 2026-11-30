// The apps' order and which of them show: one row per app with a handle,
// the app's icon and name, and a show switch, as Nextcloud's "Navigation
// bar settings". Appearance uses it for a person's own order and the
// admins' Theming for the default. Rows move by dragging the handle
// (mouse or touch) or, with the handle focused, by the arrow keys.
//
// It only reports the new arrangement; the screen that holds it saves.
import { useLayoutEffect, useRef, useState, type PointerEvent } from 'react'
import type { Arrangement } from '../../shell/appOrder'
import type { HearthModule } from '../../shell/modules'
import { Icon } from '../../ui/icons'
import { Button } from '../../ui/ui'
import { withUnshown } from './unshown'

type Props = {
  // Every app the person has, hidden ones too, in the order to show.
  apps: HearthModule[]
  // The stored arrangement the rows were drawn from.
  value: Arrangement
  onChange: (next: { order: string[]; hidden: string[] }) => void
  // Reset puts the default back; absent when there is nothing to reset.
  onReset?: () => void
}

export function AppOrder({ apps, value, onChange, onReset }: Props) {
  const ids = apps.map((a) => a.id)
  const byId = new Map(apps.map((a) => [a.id, a]))
  const hidden = new Set(value.hidden ?? [])
  // While a row is dragged the list shows where it would land; the
  // change is reported once, when it is let go.
  const [drag, setDrag] = useState<{ id: string; order: string[] } | null>(null)
  const list = useRef<HTMLOListElement>(null)
  // The handle that moved a row by keyboard keeps the focus: React moves
  // the row's element, and a moved element loses it.
  const refocus = useRef<string | null>(null)
  useLayoutEffect(() => {
    if (!refocus.current) return
    list.current?.querySelector<HTMLElement>(`[data-app="${refocus.current}"] .app-order-handle`)?.focus()
    refocus.current = null
  })
  const order = drag?.order ?? ids

  // report sends the rows' new order and hidden set, keeping what the
  // stored lists name beyond these rows (an app this person does not
  // have, such as Spaces, keeps its place: withUnshown).
  const report = (nextOrder: string[], nextHidden: Set<string>) => onChange({
    order: withUnshown(nextOrder, value.order ?? []),
    hidden: [...ids.filter((id) => nextHidden.has(id)), ...(value.hidden ?? []).filter((id) => !byId.has(id))],
  })
  const moved = (from: string[], id: string, to: number) => {
    const next = from.filter((x) => x !== id)
    next.splice(Math.max(0, Math.min(to, next.length)), 0, id)
    return next
  }
  const same = (a: string[], b: string[]) => a.every((x, i) => x === b[i])

  // The row under the pointer, by the rows' own boxes (they are all one
  // height, but a font setting may change it).
  const rowAt = (y: number) => {
    const rows = [...(list.current?.children ?? [])]
    const i = rows.findIndex((r) => y < r.getBoundingClientRect().bottom)
    return i < 0 ? rows.length - 1 : i
  }
  const down = (e: PointerEvent<HTMLButtonElement>, id: string) => {
    if (e.button !== 0) return
    e.currentTarget.setPointerCapture(e.pointerId)
    setDrag({ id, order: ids })
  }
  const move = (e: PointerEvent<HTMLButtonElement>) => {
    if (!drag) return
    const next = moved(drag.order, drag.id, rowAt(e.clientY))
    if (!same(next, drag.order)) setDrag({ id: drag.id, order: next })
  }
  const up = () => {
    if (!drag) return
    if (!same(drag.order, ids)) report(drag.order, hidden)
    setDrag(null)
  }
  const key = (e: React.KeyboardEvent, id: string, i: number) => {
    const to = e.key === 'ArrowUp' ? i - 1 : e.key === 'ArrowDown' ? i + 1 : e.key === 'Home' ? 0 : e.key === 'End' ? ids.length - 1 : -1
    if (to < 0 || to >= ids.length) return
    e.preventDefault()
    if (to === i) return
    refocus.current = id
    report(moved(ids, id, to), hidden)
  }

  return (
    <div className="setting setting-block app-order">
      <div className="setting-row">
        <span className="setting-label"><strong id="app-order-label">Apps</strong></span>
        <Button kind="ghost" type="button" disabled={!onReset} onClick={onReset}>Reset</Button>
      </div>
      <ol className="app-order-list" aria-labelledby="app-order-label" ref={list}>
        {order.map((id, i) => {
          const a = byId.get(id)!
          const off = hidden.has(id)
          return (
            <li key={id} data-app={id} className={`app-order-row${drag?.id === id ? ' dragging' : ''}${off ? ' off' : ''}`}>
              <button type="button" className="app-order-handle" aria-label={`Move ${a.name}, ${i + 1} of ${order.length}`}
                onPointerDown={(e) => down(e, id)} onPointerMove={move} onPointerUp={up} onPointerCancel={() => setDrag(null)}
                onKeyDown={(e) => key(e, id, i)}>
                <Icon name="drag" />
              </button>
              <Icon name={a.icon} />
              <span className="app-order-name">{a.name}</span>
              <input type="checkbox" className="switch-box" aria-label={`Show ${a.name}`} checked={!off}
                onChange={(e) => { const next = new Set(hidden); if (e.target.checked) next.delete(id); else next.add(id); report(ids, next) }} />
            </li>
          )
        })}
      </ol>
    </div>
  )
}
