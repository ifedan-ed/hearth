// Administration, Backups, Where: the places every backup goes to, how the
// last one went at each, and the dialog that adds or changes one
// (internal/backup place.go).
import { useState, type FormEvent } from 'react'
import { api, type Schemas } from '../../api/client'
import { ago } from '../../lib/format'
import { KindFields, splitValues, type Kind } from '../../ui/kindfields'
import { ask, Badge, Button, Dialog, ErrorText, Field, toast, useAction } from '../../ui/ui'
import { size } from '../files/paths'
import { type Overview } from './shared'
import { scheduleState } from './state'

type Place = Schemas['BackupPlace']
type Saved = (o: Overview) => void

export function Places({ data, onSaved }: { data: Overview; onSaved: Saved }) {
  const [open, setOpen] = useState<Place | 'new' | null>(null)
  return (
    <section className="stack backups-card" aria-label="Where">
      <h3>Where</h3>
      {data.places.length > 0 && (
        <ul className="backups-places">
          {data.places.map((p) => <Row key={p.id} p={p} data={data} onEdit={() => setOpen(p)} onSaved={onSaved} />)}
        </ul>
      )}
      <div className="actions">
        <span className="grow" />
        <Button icon="plus" kind={data.places.length ? undefined : 'primary'} onClick={() => setOpen('new')}>Add a place</Button>
      </div>
      <Dialog open={open !== null} title={open === 'new' || !open ? 'Add a place' : open.name} onClose={() => setOpen(null)}>
        {open && <PlaceForm place={open === 'new' ? undefined : open} data={data} onSaved={(o) => { setOpen(null); onSaved(o) }} />}
      </Dialog>
    </section>
  )
}

function Row({ p, data, onEdit, onSaved }: { p: Place; data: Overview; onEdit: () => void; onSaved: Saved }) {
  // What Check found stands in for the last backup until the page is left.
  const [checked, setChecked] = useState('')
  const check = useAction(async () => {
    setChecked('')
    setChecked((await api<{ status: string }>('POST', `/admin/backups/places/${p.id}/check`)).status)
  })
  const remove = useAction(async () => {
    if (!(await ask(`Remove ${p.name}? The backups stored there stay.`, 'Remove'))) return
    onSaved(await api<Overview>('DELETE', `/admin/backups/places/${p.id}`))
  })
  const kind = data.kinds.find((k) => k.name === p.kind)?.label ?? p.kind
  const last = p.last
  const held = last && !last.error ? [size(last.bytes), `${size(last.added)} new`] : []
  const wrong = checked ? (checked === 'ok' ? '' : checked) : last?.error
  return (
    <li aria-label={p.name}>
      <span className="backups-place">
        <strong>{p.name}</strong>
        <span className="muted small">{[kind, last && ago(last.started), ...held].filter(Boolean).join(' · ')}</span>
      </span>
      {check.busy ? <Badge>Checking</Badge>
        : wrong ? <Badge tone="warn">Failed</Badge>
          : checked ? <Badge tone="ok">Working</Badge>
            : <Badge tone={last && scheduleState(data).on ? 'ok' : 'neutral'}>{last ? 'Done' : 'Never'}</Badge>}
      <span className="backups-place-actions">
        <Button disabled={!data.enabled} busy={check.busy} onClick={() => void check.run()}>Check</Button>
        <Button onClick={onEdit}>Edit</Button>
        <Button busy={remove.busy} onClick={() => void remove.run()}>Remove</Button>
      </span>
      {wrong && <p className="error-text" role={checked ? 'alert' : undefined}>{wrong}</p>}
      <ErrorText error={check.error || remove.error} />
    </li>
  )
}

function PlaceForm({ place, data, onSaved }: { place?: Place; data: Overview; onSaved: Saved }) {
  const kinds = data.kinds as Kind[]
  const [name, setName] = useState(place?.name ?? '')
  const [kind, setKind] = useState(place?.kind ?? kinds[0]?.name ?? '')
  const [values, setValues] = useState<Record<string, string>>(place?.params ?? {})
  const k = kinds.find((x) => x.name === kind)
  const save = useAction(async (e: FormEvent) => {
    e.preventDefault()
    const body = { name, kind, ...splitValues(k, values) }
    onSaved(place
      ? await api<Overview>('PUT', `/admin/backups/places/${place.id}`, body)
      : await api<Overview>('POST', '/admin/backups/places', body))
    toast('Saved')
  })
  return (
    <form className="stack" onSubmit={(e) => void save.run(e)}>
      <Field label="Name" required maxLength={64} value={name} onChange={(e) => setName(e.target.value)} />
      <div className="field">
        <label htmlFor="bk-kind">Kind</label>
        <select id="bk-kind" value={kind} onChange={(e) => { setKind(e.target.value); setValues({}) }}>
          {kinds.map((x) => <option key={x.name} value={x.name}>{x.label}</option>)}
        </select>
      </div>
      {kind === 'local' && data.localRoots.length > 0 && <p className="muted small">{data.localRoots.join(', ')}</p>}
      <KindFields kind={k} values={values} onChange={setValues} storedSecrets={kind === place?.kind ? place.secrets : []} idPrefix="bk-" />
      <ErrorText error={save.error} />
      <div className="actions">
        <span className="grow" />
        <Button kind="primary" type="submit" busy={save.busy}>Save</Button>
      </div>
    </form>
  )
}
