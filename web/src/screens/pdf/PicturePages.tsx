// The pictures a new PDF is made of, a page each (New PDF's "From
// pictures" and the Make PDF action on pictures chosen in Files): their
// order (Ordered.tsx) and the paper they are fitted to. Each row shows its
// picture on the sheet as it will be, edge included.
import { useState } from 'react'
import { urls, type Item } from '../files/fapi'
import { Ordered } from './Ordered'

export type Paper = { paper: 'a4' | 'letter' | ''; margin: number }
export const PAPER: Paper = { paper: 'a4', margin: 0 }

export function PicturePages({ items, onChange, paper }: { items: Item[]; onChange: (items: Item[]) => void; paper: Paper }) {
  return <Ordered label="Pages in order" items={items} onChange={onChange} picture={(it) => <Sheet item={it} paper={paper} />} />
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
    <span className={paper.paper ? 'paper' : undefined} style={style}>
      <img src={urls.preview(item.path, 256)} alt="" loading="lazy" onLoad={(e) => setLying(e.currentTarget.naturalWidth > e.currentTarget.naturalHeight)} />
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
