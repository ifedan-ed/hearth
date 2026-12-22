// The pictures a new PDF is made of, a page each (New PDF's "From
// pictures" and the Make PDF action on pictures chosen in Files): their
// order, changed by dragging a row by its handle or with the arrow keys
// on it, and the paper they are fitted to. Each row shows its picture on
// the sheet as it will be, edge included.
import { useRef, useState } from 'react'
import { Icon } from '../../ui/icons'
import { IconButton } from '../../ui/ui'
import { urls, type Item } from '../files/fapi'
import { size } from '../files/paths'
import './pictures.css'

export type Paper = { paper: 'a4' | 'letter' | ''; margin: number }
export const PAPER: Paper = { paper: 'a4', margin: 0 }

// moved is the list with the item at one place put at another.
export function moved<T>(list: T[], from: number, to: number): T[] {
  const next = [...list]
  next.splice(to, 0, ...next.splice(from, 1))
  return next
}

export function PicturePages({ items, onChange, paper }: { items: Item[]; onChange: (items: Item[]) => void; paper: Paper }) {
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
    <ol className="pages" aria-label="Pages in order" ref={list}>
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
          <Sheet item={it} paper={paper} />
          <span className="pages-name"><span dir="auto">{it.name}</span><span className="muted">{size(it.size)}</span></span>
          {items.length > 1 && <IconButton type="button" icon="x" label={`Leave out ${it.name}`} onClick={() => onChange(items.filter((x) => x.id !== it.id))} />}
        </li>
      ))}
    </ol>
  )
}

// Sheet is the page in small: white paper lying or standing as its
// picture does, or no paper at all when the page is the picture's size.
function Sheet({ item, paper }: { item: Item; paper: Paper }) {
  const [lying, setLying] = useState(false)
  const [w, h] = paper.paper === 'letter' ? [216, 279] : [210, 297]
  // The sheet's long side fills the row's square, and so its edge is a
  // share of that side.
  const style = paper.paper ? { aspectRatio: lying ? `${h} / ${w}` : `${w} / ${h}`, [lying ? 'width' : 'height']: '100%', padding: `${(paper.margin / h) * 100}%` } : undefined
  return (
    <span className="pages-sheet">
      <span className={paper.paper ? 'paper' : undefined} style={style}>
        <img src={urls.preview(item.path, 256)} alt="" loading="lazy" onLoad={(e) => setLying(e.currentTarget.naturalWidth > e.currentTarget.naturalHeight)} />
      </span>
    </span>
  )
}

// PaperFields choose the sheet and the empty edge around each picture.
export function PaperFields({ value, onChange }: { value: Paper; onChange: (p: Paper) => void }) {
  return (
    <div className="pages-paper">
      <label className="stack">Page size
        <select value={value.paper} onChange={(e) => onChange({ ...value, paper: e.target.value as Paper['paper'] })}>
          <option value="a4">A4</option><option value="letter">Letter</option><option value="">As the picture</option>
        </select>
      </label>
      {value.paper && (
        <label className="stack">Margins
          <select value={value.margin} onChange={(e) => onChange({ ...value, margin: Number(e.target.value) })}>
            <option value={0}>None</option><option value={10}>Narrow</option><option value={20}>Wide</option>
          </select>
        </label>
      )}
    </div>
  )
}
