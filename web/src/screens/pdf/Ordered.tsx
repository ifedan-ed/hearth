// Files in the order they become pages (a new PDF's pictures, the PDFs of
// a merge): changed by dragging a row by its handle or with the arrow keys
// on it, and with buttons where a list asks for them.
import { useRef, useState, type ReactNode } from 'react'
import { Icon } from '../../ui/icons'
import { IconButton } from '../../ui/ui'
import type { Item } from '../files/fapi'
import { size } from '../files/paths'
import './pictures.css'

// moved is the list with the item at one place put at another.
export function moved<T>(list: T[], from: number, to: number): T[] {
  const next = [...list]
  next.splice(to, 0, ...next.splice(from, 1))
  return next
}

/** Ordered is the list; picture draws a row's page in small. */
export function Ordered({ label, items, onChange, picture, buttons }: {
  label: string; items: Item[]; onChange: (items: Item[]) => void; picture: (it: Item) => ReactNode; buttons?: boolean
}) {
  const list = useRef<HTMLOListElement>(null)
  const [held, setHeld] = useState<number | null>(null)
  const put = (from: number, to: number) => {
    if (to === from || to < 0 || to >= items.length) return
    onChange(moved(items, from, to))
  }
  // The held row goes where the finger is: rows are of one height, so the
  // row under it is the place, and a place out of view is brought in.
  const drag = (y: number) => {
    const from = items.findIndex((it) => it.id === held)
    if (from < 0 || !list.current) return
    const rows = [...list.current.children]
    const under = rows.findIndex((r) => y < r.getBoundingClientRect().bottom)
    const to = under < 0 ? rows.length - 1 : under
    rows[to].scrollIntoView({ block: 'nearest' })
    put(from, to)
  }
  return (
    <ol className="pages" aria-label={label} ref={list}>
      {items.map((it, i) => (
        <li key={it.id} className={held === it.id ? 'held' : undefined}>
          <button type="button" className="pages-handle" aria-label={`Move ${it.name}`} title="Move"
            onPointerDown={(e) => { e.currentTarget.setPointerCapture(e.pointerId); setHeld(it.id) }}
            onPointerMove={(e) => { if (held === it.id) drag(e.clientY) }}
            onPointerUp={() => setHeld(null)} onPointerCancel={() => setHeld(null)}
            onKeyDown={(e) => {
              const by = e.key === 'ArrowUp' ? -1 : e.key === 'ArrowDown' ? 1 : 0
              if (!by) return
              e.preventDefault()
              put(i, i + by)
            }}><Icon name="drag" size={20} /></button>
          <span className="pages-sheet">{picture(it)}</span>
          <span className="pages-name"><span dir="auto">{it.name}</span><span className="muted">{size(it.size)}</span></span>
          {buttons && <IconButton type="button" icon="chevronUp" label={`Move ${it.name} up`} disabled={i === 0} onClick={() => put(i, i - 1)} />}
          {buttons && <IconButton type="button" icon="chevronDown" label={`Move ${it.name} down`} disabled={i === items.length - 1} onClick={() => put(i, i + 1)} />}
          {(buttons || items.length > 1) && <IconButton type="button" icon="x" label={`Leave out ${it.name}`} onClick={() => onChange(items.filter((x) => x.id !== it.id))} />}
        </li>
      ))}
    </ol>
  )
}
