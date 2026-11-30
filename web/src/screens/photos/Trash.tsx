// Photos' trash: the photos and videos deleted from Photos or Files (Files'
// own trash, with its expiry), as pictures. Put back or delete for good.
// Nothing here opens, so a click on a picture selects it (ui/selection);
// the actions are in the selection bar.
import { useEffect, useMemo, useState } from 'react'
import { ApiError } from '../../api/client'
import { arraySource, SelectBox, SelectionBar, useSelection, type BarAction } from '../../ui/selection'
import { Empty, ErrorText, IconButton, Loading, ask, toast } from '../../ui/ui'
import { filesApi } from '../files/fapi'
import { photosApi, trashTierURL, type Deleted } from './api'
import { thumbHashURL } from './timeline/thumbhash'

export function Trash() {
  const [items, setItems] = useState<Deleted[] | null>(null)
  const [error, setError] = useState<unknown>(null)
  const load = () => photosApi.trash().then((r) => setItems(r.items), setError)
  useEffect(() => { load() }, [])
  const rows = useMemo(() => items ?? [], [items])
  const source = useMemo(() => arraySource(rows, (it) => it.trashId), [rows])
  // The squares wrap to the width: the arrows step through them in reading order.
  const sel = useSelection({ source, version: rows, step: (i, k) => (k === 'ArrowLeft' || k === 'ArrowUp' ? i - 1 : i + 1) })
  if (!items) return error ? <ErrorText error={error} /> : <Loading />
  if (items.length === 0) return <Empty icon="trash" text="The trash is empty" />
  const run = async (what: 'restore' | 'purge') => {
    const list = rows.filter((it) => sel.keys.has(it.trashId))
    if (what === 'purge' && !(await ask(`Delete ${list.length === 1 ? 'this photo' : list.length + ' photos'} for good?`, 'Delete for good'))) return
    try {
      for (const it of list) await (what === 'restore' ? filesApi.restore(it.trashId) : filesApi.purge(it.trashId))
      toast(what === 'restore' ? 'Put back' : 'Deleted')
    } catch (e) {
      toast(e instanceof ApiError ? e.message : 'That did not work')
    }
    sel.clear()
    load()
  }
  const actions: BarAction[] = [
    { label: 'Put back', icon: 'restore', run: () => run('restore') },
    { label: 'Delete for good', icon: 'trash', danger: true, run: () => run('purge') },
  ]
  return (
    <div onKeyDown={sel.onKeyDown}>
      <div className="ph-trash-actions">
        <IconButton icon="select" label="Select" onClick={sel.enter} />
      </div>
      <SelectionBar sel={sel} actions={actions} label="Selection" />
      <ul className="ph-trash" role="grid" aria-label="Deleted photos" {...sel.listProps} onKeyDown={undefined}>
        {rows.map((it, i) => (
          <li key={it.trashId} role="row" {...sel.rowProps(i)} aria-label={it.name} className="ph-trash-tile"
            style={{ backgroundImage: it.thumbhash ? `url(${thumbHashURL(it.thumbhash)})` : undefined }} onClick={() => sel.toggle(i)}>
            <img src={trashTierURL(it.trashId)} alt="" loading="lazy" onError={(e) => ((e.target as HTMLImageElement).style.display = 'none')} />
            <SelectBox sel={sel} i={i} label={it.name} round className="ph-check" />
          </li>
        ))}
      </ul>
    </div>
  )
}
