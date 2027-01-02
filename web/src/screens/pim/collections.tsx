// Address books and task lists share these pieces: the collection
// dialog (name and colour), sharing with people, groups and teams, and
// the colour dot. Calendars use the same collections API.
import { useEffect, useState, type FormEvent } from 'react'
import { api, type Schemas } from '../../api/client'
import { Button, Dialog, ErrorText, Field, IconButton, Loading, useAction } from '../../ui/ui'
import { Icon } from '../../ui/icons'
import '../../ui/shared.css'

export type Collection = Schemas['Collection']
export type CollectionShare = Schemas['CollectionShare']

export const palette = ['#0082c9', '#c2410c', '#15803d', '#7c3aed', '#db2777', '#0e7490', '#a16207', '#4b5563']

export async function collections(kind?: 'calendar' | 'addressbook'): Promise<Collection[]> {
  const r = await api<{ collections: Collection[] | null }>('GET', '/pim/collections' + (kind ? `?kind=${kind}` : ''))
  return r.collections ?? []
}

export function Dot({ color }: { color: string }) {
  return <span className="cdot" style={{ background: color || 'var(--muted)' }} aria-hidden />
}

// CollectionDialog makes or changes an address book or task list.
export function CollectionDialog({ open, kind, edit, onClose, onSaved }: {
  open: boolean; kind: 'calendar' | 'addressbook'; edit?: Collection | null; onClose: () => void; onSaved: (c: Collection) => void
}) {
  const [name, setName] = useState('')
  const [color, setColor] = useState(palette[0])
  useEffect(() => {
    if (!open) return
    setName(edit?.name ?? '')
    setColor(edit?.color || palette[Math.floor(Math.random() * palette.length)])
  }, [open, edit])
  const act = useAction(async () => {
    const body = edit
      ? { name, color, description: edit.description, order: edit.order, timeZone: edit.timeZone, components: edit.components, hidden: edit.hidden }
      : { kind, name, color, components: kind === 'calendar' ? ['VTODO'] : undefined }
    const c = edit
      ? await api<Collection>('PATCH', `/pim/collections/${edit.id}`, body)
      : await api<Collection>('POST', '/pim/collections', body)
    onSaved(c)
    onClose()
  })
  const noun = kind === 'addressbook' ? 'address book' : 'list'
  const submit = (e: FormEvent) => {
    e.preventDefault()
    void act.run()
  }
  return (
    <Dialog open={open} title={edit ? `Edit ${noun}` : `New ${noun}`} onClose={onClose}>
      <form onSubmit={submit} className="stack">
        <Field label="Name" value={name} onChange={(e) => setName(e.target.value)} required maxLength={200} autoFocus />
        <fieldset className="swatches">
          <legend>Colour</legend>
          {palette.map((c) => (
            <button type="button" key={c} className={c === color ? 'on' : ''} style={{ background: c }} aria-label={`Colour ${c}`} aria-pressed={c === color} onClick={() => setColor(c)} />
          ))}
          <input type="color" aria-label="Another colour" value={color.slice(0, 7)} onChange={(e) => setColor(e.target.value)} />
        </fieldset>
        <ErrorText error={act.error} />
        <div className="actions">
          <Button type="button" onClick={onClose}>Cancel</Button>
          <Button kind="primary" busy={act.busy} type="submit">{edit ? 'Save' : 'Create'}</Button>
        </div>
      </form>
    </Dialog>
  )
}

type Recipient = { id: number; name: string; sub?: string; guest?: boolean }
type Recipients = { people: Recipient[] | null; groups: Recipient[] | null; teams: Recipient[] | null }

// ShareDialog shares a collection (owner only), read-only or writable.
export function ShareDialog({ coll, onClose }: { coll: Collection | null; onClose: () => void }) {
  const [shares, setShares] = useState<CollectionShare[] | null>(null)
  const [error, setError] = useState<unknown>(null)
  const [q, setQ] = useState('')
  const [found, setFound] = useState<Recipients | null>(null)
  const act = useAction(async (f: () => Promise<void>) => f())
  useEffect(() => {
    setShares(null)
    setError(null)
    setQ('')
    setFound(null)
    if (!coll) return
    let live = true
    api<{ shares: CollectionShare[] | null }>('GET', `/pim/collections/${coll.id}/shares`).then((r) => { if (live) setShares(r.shares ?? []) }, (e: unknown) => { if (live) setError(e) })
    return () => { live = false }
  }, [coll])
  useEffect(() => {
    if (!coll || q.trim().length < 1) {
      setFound(null)
      return
    }
    let live = true
    const t = setTimeout(() => {
      api<Recipients>('GET', '/shares/recipients?q=' + encodeURIComponent(q.trim())).then((r) => { if (live) setFound(r) }, () => { if (live) setFound(null) })
    }, 200)
    return () => { live = false; clearTimeout(t) }
  }, [q, coll])
  if (!coll) return <Dialog open={false} title="" onClose={onClose}>{null}</Dialog>
  const add = (type: 'user' | 'group' | 'team', r: Recipient) => act.run(async () => {
    // Shared with them already: what they may do stays.
    if (shares?.some((x) => x.type === type && x.withId === r.id)) return setQ('')
    const sh = await api<CollectionShare>('POST', `/pim/collections/${coll.id}/shares`, { type, withId: r.id, writable: false })
    setShares((xs) => [...(xs ?? []).filter((x) => x.id !== sh.id), sh])
    setQ('')
  })
  const setWritable = (sh: CollectionShare, writable: boolean) => act.run(async () => {
    setShares((xs) => xs?.map((x) => (x.id === sh.id ? { ...x, writable } : x)) ?? null)
    try {
      await api('POST', `/pim/collections/${coll.id}/shares`, { type: sh.type, withId: sh.withId, writable })
    } catch (e) {
      setShares((xs) => xs?.map((x) => (x.id === sh.id ? sh : x)) ?? null)
      throw e
    }
  })
  const remove = (sh: CollectionShare) => act.run(async () => {
    await api('DELETE', `/pim/collections/${coll.id}/shares/${sh.id}`)
    setShares((xs) => xs?.filter((x) => x.id !== sh.id) ?? null)
  })
  const options = found ? [
    ...(found.people ?? []).map((r) => ({ type: 'user' as const, r, icon: 'user' as const })),
    ...(found.groups ?? []).map((r) => ({ type: 'group' as const, r, icon: 'users' as const })),
    ...(found.teams ?? []).map((r) => ({ type: 'team' as const, r, icon: 'users' as const })),
  ] : []
  return (
    <Dialog open title={`Share ${coll.name}`} onClose={onClose}>
      <div className="stack">
        <Field label="Share with" placeholder="Name, group or team" value={q} onChange={(e) => setQ(e.target.value)} autoFocus />
        {options.length > 0 && (
          <div className="picker" role="listbox" aria-label="People, groups and teams">
            {options.map((o) => (
              <button key={o.type + o.r.id} role="option" aria-selected={false} onClick={() => void add(o.type, o.r)}>
                <Icon name={o.icon} size={18} /><span>{o.r.name}</span>{o.r.sub && <span className="muted">{o.r.sub}</span>}
              </button>
            ))}
          </div>
        )}
        {shares === null ? (error ? <ErrorText error={error} /> : <Loading />) : shares.length === 0 ? <p className="muted">Not shared with anyone</p> : (
          <ul className="share-list">
            {shares.map((sh) => (
              <li key={sh.id}>
                <Icon name={sh.type === 'user' ? 'user' : 'users'} size={18} />
                <span className="share-name">{sh.displayName || sh.withName}</span>
                <label className="share-write"><input type="checkbox" checked={sh.writable} onChange={(e) => void setWritable(sh, e.target.checked)} />Can edit</label>
                <IconButton icon="x" label={`Stop sharing with ${sh.withName}`} onClick={() => void remove(sh)} />
              </li>
            ))}
          </ul>
        )}
        <ErrorText error={act.error} />
      </div>
    </Dialog>
  )
}
