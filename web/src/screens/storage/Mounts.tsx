// External storage, as a person (their own) or an admin (for everyone or
// some groups) manages it. The form for each kind is built from the fields
// the server lists, so a new kind needs no change here.
import { useEffect, useState, type FormEvent, type ReactNode } from 'react'
import { api, wordsOf, type Schemas } from '../../api/client'
import { useData } from '../../lib/data'
import { useUsable } from '../../lib/usable'
import { Icon } from '../../ui/icons'
import { KindFields, splitValues } from '../../ui/kindfields'
import { ask, Badge, Button, Dialog, Empty, ErrorText, Field, toast, useAction } from '../../ui/ui'
import { Waiting } from '../../ui/waiting'

type Mount = Schemas['Mount']
type Kind = Schemas['Kind']

export function Mounts({ admin }: { admin: boolean }) {
  const base = admin ? '/admin/mounts' : '/me/mounts'
  const { data, error, reload } = useData(() => api<Schemas['MountsOutputBody']>('GET', base), [base])
  const kinds = useData(() => api<Schemas['KindsOutputBody']>('GET', base + '/kinds'), [base])
  const groups = useData(async () => (admin ? api<Schemas['GroupsOutputBody']>('GET', '/admin/groups') : null), [admin])
  const [open, setOpen] = useState<Mount | 'new' | null>(null)
  const [status, setStatus] = useState<Record<number, string>>({})
  useUsable(data !== null)
  useEffect(() => {
    const p = new URLSearchParams(location.search)
    if (p.get('connected')) toast(`${p.get('connected')} connected`)
  }, [])
  const check = useAction(async (m: Mount) => {
    setStatus((s) => ({ ...s, [m.id]: '…' }))
    const said = await api<Schemas['CheckOutputBody']>('POST', `${base}/${m.id}/check`).then((r) => r.status, (e) => wordsOf(e))
    setStatus((s) => ({ ...s, [m.id]: said }))
  })
  const kindLabel = (k: string) => kinds.data?.kinds.find((x) => x.name === k)?.label ?? k
  const list = data?.mounts ?? []
  return (
    <div className="stack">
      <div className="toolbar"><span className="grow" /><Button kind="primary" icon="plus" onClick={() => setOpen('new')}>Add storage</Button></div>
      {data === null ? <Waiting error={error} retry={reload} /> : list.length === 0 ? <Empty icon="monitor" text="No external storage" /> : (
        <ul className="list">
          {list.map((m) => (
            <li key={m.id}>
              <button className="list-main" onClick={() => setOpen(m)}>
                <span className="list-icon"><Icon name="monitor" /></span>
                <span className="list-text">
                  <span className="list-title">{m.name}</span>
                  <span className="muted">{kindLabel(m.kind)}{m.readOnly ? ' · read-only' : ''}</span>
                </span>
              </button>
              {status[m.id] && <Badge tone={status[m.id] === 'ok' ? 'ok' : status[m.id] === '…' ? 'neutral' : 'warn'}>{status[m.id] === 'ok' ? 'Working' : status[m.id] === '…' ? 'Checking' : 'Failed'}</Badge>}
              <Button kind="ghost" onClick={() => check.run(m)}>Check</Button>
            </li>
          ))}
        </ul>
      )}
      {Object.entries(status).filter(([, v]) => v !== 'ok' && v !== '…').map(([id, v]) => (
        <div key={id} className="error-text" role="alert">{list.find((m) => String(m.id) === id)?.name}: {v}</div>
      ))}
      <MountDialog mount={open} kinds={kinds.data?.kinds ?? []} groups={groups.data?.groups ?? []} base={base} admin={admin}
        wait={kinds.data && (groups.data || !admin) ? null : <Waiting error={kinds.error || groups.error} retry={() => Promise.all([kinds.reload(), groups.reload()])} />}
        onClose={() => setOpen(null)} onSaved={() => { setOpen(null); void reload() }} />
    </div>
  )
}

function MountDialog({ mount, kinds, groups, base, admin, wait, onClose, onSaved }: {
  // wait stands for the form until the kinds and the groups are here.
  mount: Mount | 'new' | null; kinds: Kind[]; groups: Schemas['GroupInfo'][]; base: string; admin: boolean; wait: ReactNode; onClose: () => void; onSaved: () => void
}) {
  // made: a new one that is saved and could not be connected yet.
  const [made, setMade] = useState<Mount | null>(null)
  const existing = mount && mount !== 'new' ? mount : made
  const [kind, setKind] = useState('')
  const [name, setName] = useState('')
  const [values, setValues] = useState<Record<string, string>>({})
  const [groupIds, setGroupIds] = useState<number[]>([])
  useEffect(() => {
    const from = mount && mount !== 'new' ? mount : null
    setMade(null)
    setKind(from?.kind ?? kinds[0]?.name ?? '')
    setName(from?.name ?? '')
    setValues({ ...(from?.params ?? {}), ...(from?.readOnly ? { read_only: 'true' } : {}) })
    setGroupIds(from?.groupIds ?? [])
  }, [mount, kinds]) // eslint-disable-line react-hooks/exhaustive-deps
  const k = kinds.find((x) => x.name === kind)
  const save = useAction(async (connect: boolean) => {
    const { params, secret } = splitValues(k, values, ['read_only'])
    const body = { name, kind, params, secret, readOnly: values.read_only === 'true', groupIds: admin ? groupIds : undefined }
    const m = existing
      ? await api<Mount>('PUT', `${base}/${existing.id}`, body)
      : await api<Mount>('POST', base, body)
    if (connect) {
      if (!existing) setMade(m)
      const r = await api<Schemas['ConnectOutputBody']>('POST', `${base}/${m.id}/connect`)
      location.assign(r.url)
      return
    }
    toast('Saved')
    onSaved()
  })
  const del = useAction(async () => {
    if (!existing || !(await ask(`Remove ${existing.name}? Its files stay where they are.`, 'Remove'))) return
    await api('DELETE', `${base}/${existing.id}`)
    onSaved()
  })
  const submit = (e: FormEvent) => { e.preventDefault(); void save.run(false) }
  return (
    <Dialog open={mount !== null} title={existing ? existing.name : 'Add storage'} onClose={made ? onSaved : onClose} wide>
      {wait || <form className="stack" onSubmit={submit}>
        {!existing && (
          <div className="field">
            <label htmlFor="mount-kind">Kind</label>
            <select id="mount-kind" value={kind} onChange={(e) => { setKind(e.target.value); setValues({}) }}>
              {kinds.map((x) => <option key={x.name} value={x.name}>{x.label}</option>)}
            </select>
          </div>
        )}
        <Field label="Folder name" required maxLength={64} value={name} onChange={(e) => setName(e.target.value)} />
        <KindFields kind={k} values={values} onChange={setValues} storedSecrets={existing?.secrets ?? []} idPrefix="m-" />
        {admin && groups.length > 0 && (
          <fieldset className="choice">
            <legend>Only for groups</legend>
            {groups.map((g) => (
              <label key={g.id}><input type="checkbox" checked={groupIds.includes(g.id)}
                onChange={(e) => setGroupIds(e.target.checked ? [...groupIds, g.id] : groupIds.filter((x) => x !== g.id))} />{g.name}</label>
            ))}
          </fieldset>
        )}
        <ErrorText error={save.error || del.error} />
        <div className="actions">
          {existing && <Button kind="danger" type="button" icon="trash" onClick={() => del.run()}>Remove</Button>}
          <span className="grow" />
          {k?.oauth && <Button type="button" onClick={() => save.run(true)} busy={save.busy}>{existing?.secrets.includes('refresh_token') ? 'Reconnect' : 'Save and connect'}</Button>}
          <Button kind="primary" type="submit" busy={save.busy}>Save</Button>
        </div>
      </form>}
    </Dialog>
  )
}

// The personal and admin settings sections (registered in modules/files.ts).
export function PersonalStorage() {
  return <Mounts admin={false} />
}
export function AdminStorage() {
  return <Mounts admin />
}
