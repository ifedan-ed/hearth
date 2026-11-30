// A space's list, as SharePoint's: the Tables grid of its items in the
// space's frame (a list is a table of the space: internal/tables), with what
// Spaces adds: the form, alerts, the list's settings and permissions, and
// an item's sidebar with its details, versions, approvals, sign-offs and
// permissions.
import { useCallback, useEffect, useMemo, useState, type FormEvent } from 'react'
import { api, ApiError } from '../../api/client'
import { useData } from '../../lib/data'
import { Link, navigate } from '../../lib/router'
import { useUsable } from '../../lib/usable'
import { Icon } from '../../ui/icons'
import { AppSidebar } from '../../ui/layout'
import { ask, Badge, Button, Dialog, Empty, ErrorText, Field, IconButton, Loading, toast, useAction } from '../../ui/ui'
import { ColumnDialog, ValueView, ValuesForm, type Names } from '../tables/columns'
import { TableView } from '../tables/TableView'
import { SpacePermissionsDialog } from './perms'
import { columnKinds } from '../tables/tapi'
import { can, listHref, spaceHref, type Alert, type Approval, type Column, type FormView, type Item, type ItemVersion, type ListInfo, type ListPage } from './sapi'
import { SpacePage, type SpaceCtx } from './SpacesScreen'
import { SignOffDialog } from './signoff'
import './list.css'

const when = new Intl.DateTimeFormat(undefined, { dateStyle: 'medium', timeStyle: 'short' })

export default function ListScreen({ ctx, listId, item }: { ctx: SpaceCtx; listId: number; item?: number }) {
  const { space } = ctx
  const [viewId, setViewId] = useState(0)
  const [open, setOpen] = useState<number | undefined>(item)
  const [names, setNames] = useState<Names>({ people: {}, lookups: {} })
  const [refresh, setRefresh] = useState(0)
  const [dialog, setDialog] = useState<'' | 'settings' | 'perms'>('')
  const [lookupItems, setLookupItems] = useState<FormView['lookups'] | undefined>()

  // The list's own settings and columns (its rows are the grid's: the
  // Tables routes, through Spaces' rules).
  const { data: page, error, reload: load } = useData(() => api<ListPage>('GET', `/spaces/${space.id}/lists/${listId}?limit=1`), [space.id, listId])
  useEffect(() => setOpen(item), [item])
  useUsable(page !== null || !!error)

  // The items a lookup column may pick come with the list's form, asked
  // for when an item's values open.
  // The columns as the grid last had them (it adds and changes them).
  const [gridColumns, setColumns] = useState<Column[] | null>(null)
  const columns = useMemo(() => gridColumns ?? page?.columns ?? [], [gridColumns, page])
  const needLookups = columns.some((c) => c.kind === 'lookup')
  useEffect(() => {
    if (!needLookups || open === undefined) return
    api<FormView>('GET', `/spaces/${space.id}/lists/${listId}/form`).then((f) => setLookupItems(f.lookups), () => setLookupItems(undefined))
  }, [needLookups, open, space.id, listId])

  if (error) {
    const gone = error instanceof ApiError && error.status === 404
    return <SpacePage title="List"><Empty icon="table" text={gone ? 'This list does not exist or is not shared with you' : 'The list could not be opened'} /></SpacePage>
  }
  if (!page) return <Loading />
  const { list } = page
  const full = can(list.level, 'full')
  const openItem = (id?: number) => {
    setOpen(id)
    navigate(listHref(space.slug, listId) + (id ? `?item=${id}` : ''), true)
  }
  const changed = () => {
    void load()
    setRefresh((n) => n + 1)
    void ctx.reloadContents()
  }

  return (
    <SpacePage title={list.title} wide actions={
      <>
        {page.canAdd && <Link href={`${listHref(space.slug, listId)}/form`} className="btn btn-secondary"><Icon name="form" size={18} /><span>Form</span></Link>}
        <AlertMenu ctx={ctx} listId={listId} />
        {full && <IconButton icon="settings" label="List settings" onClick={() => setDialog('settings')} />}
      </>
    }>
      {list.description && <p className="muted list-desc">{list.description}</p>}
      <div className="list-table">
        <TableView id={listId} view={viewId} onView={setViewId} onGone={() => navigate(spaceHref(space.slug))} refresh={refresh} untitled
          spacePerms={full ? () => setDialog('perms') : undefined} lookupLists={ctx.contents.lists}
          onOpenRow={(r, n, cs) => { setNames(n); setColumns(cs); openItem(r.id) }} />
      </div>
      {open !== undefined && (
        <ItemSidebar key={open} ctx={ctx} list={list} columns={columns} id={open} names={names} lookupItems={lookupItems}
          onClose={() => openItem(undefined)} onChanged={changed} />
      )}
      {full && (
        <>
          <ListSettings open={dialog === 'settings'} ctx={ctx} list={list} columns={columns} onClose={() => setDialog('')}
            onChanged={changed} onPermissions={() => setDialog('perms')} />
          <SpacePermissionsDialog open={dialog === 'perms'} onClose={() => setDialog('')} space={space.id} object={{ kind: 'list', id: listId }} title={list.title} />
        </>
      )}
    </SpacePage>
  )
}

// ItemSidebar is one item's details, versions, approvals and permissions.
function ItemSidebar({ ctx, list, columns, id, names, lookupItems, onClose, onChanged }: {
  ctx: SpaceCtx; list: ListInfo; columns: Column[]; id: number; names: Names; lookupItems?: FormView['lookups']; onClose: () => void; onChanged: () => void
}) {
  const base = `/spaces/${ctx.space.id}/lists/${list.id}/items/${id}`
  const [it, setIt] = useState<Item | null>(null)
  const [missing, setMissing] = useState(false)
  const [tab, setTab] = useState('details')
  const [perms, setPerms] = useState(false)
  const reload = useCallback(async () => {
    try {
      setIt(await api<Item>('GET', base))
    } catch {
      setMissing(true)
    }
  }, [base])
  useEffect(() => {
    void reload()
  }, [reload])
  const save = useAction(async (changed: Record<string, unknown>) => {
    if (!it || Object.keys(changed).length === 0) return
    setIt(await api<Item>('PATCH', base, { version: it.version, data: changed }))
    toast('Saved')
    onChanged()
  })
  const del = useAction(async () => {
    if (!(await ask('Delete this item?', 'Delete'))) return
    await api('DELETE', base)
    onChanged()
    onClose()
  })
  const full = can(list.level, 'full')
  const title = it ? (typeof it.data.title === 'string' && it.data.title) || `#${it.id}` : missing ? 'Not found' : '…'
  const conflict = save.error instanceof ApiError && save.error.status === 409
  const person = (n?: number) => (n ? names.people[String(n)] ?? '' : '')
  const calculated = columns.filter((c) => c.kind === 'calculated')
  return (
    <AppSidebar label="Item" title={title} subtitle={it ? `Modified ${when.format(new Date(it.modified))}${it.modifiedBy ? ` by ${person(it.modifiedBy)}` : ''}` : undefined}
      onClose={onClose} tab={tab} onTab={setTab}
      tabs={[{ id: 'details', label: 'Details', icon: 'info' }, { id: 'versions', label: 'Versions', icon: 'history' }, { id: 'approvals', label: 'Approvals', icon: 'approve' }]}
      actions={it && (
        <>
          {full && <IconButton icon="shield" label="Item permissions" onClick={() => setPerms(true)} />}
          {it.canEdit && <IconButton icon="trash" label="Delete item" onClick={() => void del.run()} />}
        </>
      )}>
      {missing ? <Empty icon="table" text="This item does not exist or is not shared with you" /> : !it ? <Loading /> : (
        <>
          {tab === 'details' && (
            <div className="stack">
              {it.approval && it.approval !== 'approved' && <div><Badge tone="warn">{it.approval === 'pending' ? 'Waiting for approval' : 'Rejected'}</Badge></div>}
              {it.canEdit ? (
                <ValuesForm columns={columns} values={it.data} names={names} lookupItems={lookupItems} submitLabel="Save"
                  busy={save.busy} error={conflict ? undefined : save.error} onSubmit={(d) => void save.run(d)} />
              ) : <Props columns={columns.filter((c) => c.kind !== 'calculated')} data={it.data} names={names} />}
              {calculated.length > 0 && <Props columns={calculated} data={it.data} names={names} />}
              {conflict && (
                <div className="error-text list-conflict" role="alert">
                  Changed meanwhile.<Button kind="ghost" onClick={() => { save.setError(null); void reload() }}>Reload</Button>
                </div>
              )}
              <ErrorText error={del.error} />
              <p className="muted list-meta-line">Created {when.format(new Date(it.created))}{it.createdBy ? ` by ${person(it.createdBy)}` : ''} · Version {it.version}</p>
            </div>
          )}
          {tab === 'versions' && <Versions base={base} columns={columns} names={names} />}
          {tab === 'approvals' && <ItemApprovals ctx={ctx} list={list} id={id} canAsk={it.canEdit} />}
        </>
      )}
      {full && <SpacePermissionsDialog open={perms} onClose={() => { setPerms(false); void reload(); onChanged() }} space={ctx.space.id}
        object={{ kind: 'item', id, listId: list.id }} title={title} />}
    </AppSidebar>
  )
}

// Props shows values read-only, label over value.
function Props({ columns, data, names }: { columns: Column[]; data: Record<string, unknown>; names: Names }) {
  return (
    <dl className="list-props">
      {columns.map((c) => (
        <div key={c.key}><dt>{c.title}</dt><dd><ValueView col={c} value={data[c.key]} names={names} /></dd></div>
      ))}
    </dl>
  )
}

// Versions lists an item's earlier values, newest first.
function Versions({ base, columns, names }: { base: string; columns: Column[]; names: Names }) {
  const [vs, setVs] = useState<ItemVersion[] | null>(null)
  const [error, setError] = useState<unknown>(null)
  useEffect(() => {
    api<{ versions: ItemVersion[] }>('GET', `${base}/versions`).then((r) => setVs(r.versions), setError)
  }, [base])
  if (error) return <ErrorText error={error} />
  if (!vs) return <Loading />
  if (vs.length === 0) return <Empty icon="history" text="No earlier versions" />
  return (
    <ol className="list-versions">
      {vs.map((v) => (
        <li key={v.version}>
          <span><strong>Version {v.version}</strong> <span className="muted">{when.format(new Date(v.modified))}{v.modifiedBy && ` · ${v.modifiedBy}`}</span></span>
          <Props columns={columns.filter((c) => v.data[c.key] !== undefined)} data={v.data} names={names} />
        </li>
      ))}
    </ol>
  )
}

const statusName: Record<string, string> = { pending: 'Waiting', approved: 'Approved', rejected: 'Rejected', cancelled: 'Withdrawn' }
const purposeName: Record<string, string> = { publish: 'Publishing', content: 'Content approval', signoff: 'Sign-off' }

// ItemApprovals is an item's approval history, and a sign-off to ask for.
function ItemApprovals({ ctx, list, id, canAsk }: { ctx: SpaceCtx; list: ListInfo; id: number; canAsk: boolean }) {
  const [aps, setAps] = useState<Approval[] | null>(null)
  const [asking, setAsking] = useState(false)
  const load = useCallback(() => {
    api<{ approvals: Approval[] }>('GET', `/spaces/${ctx.space.id}/approvals?target=item&object=${id}`).then((r) => setAps(r.approvals), () => setAps([]))
  }, [ctx.space.id, id])
  useEffect(load, [load])
  return (
    <div className="stack">
      {canAsk && <div><Button icon="approve" onClick={() => setAsking(true)}>Request sign-off</Button></div>}
      {!aps ? <Loading /> : aps.length === 0 ? <Empty icon="approve" text="No approvals" /> : (
        <ul className="list-approvals" aria-label="Approvals">
          {aps.map((a) => (
            <li key={a.id}>
              <span className="row"><strong>{purposeName[a.purpose]}</strong><Badge tone={a.status === 'approved' ? 'ok' : a.status === 'pending' ? 'warn' : 'neutral'}>{statusName[a.status]}</Badge></span>
              <span className="muted">{a.requester} · {when.format(new Date(a.createdAt))}{a.dueAt && ` · due ${when.format(new Date(a.dueAt))}`}</span>
              {a.message && <span>{a.message}</span>}
              {a.responses.map((r, i) => <span key={i} className="muted">{r.name}: {r.decision}{r.comment && ` (${r.comment})`}</span>)}
            </li>
          ))}
        </ul>
      )}
      <SignOffDialog open={asking} onClose={() => setAsking(false)} space={ctx.space.id}
        target={{ target: 'item', targetId: id, containerId: list.id }} onSent={load} />
    </div>
  )
}

// AlertMenu asks to be told of changes to the list: at once, daily, or
// not at all.
function AlertMenu({ ctx, listId }: { ctx: SpaceCtx; listId: number }) {
  const [freq, setFreq] = useState<string | null>(null)
  useEffect(() => {
    api<{ alerts: Alert[] }>('GET', `/spaces/${ctx.space.id}/alerts`)
      .then((r) => setFreq(r.alerts.find((a) => a.listId === listId)?.frequency ?? ''), () => setFreq(''))
  }, [ctx.space.id, listId])
  const set = useAction(async (f: string) => {
    await api('PUT', `/spaces/${ctx.space.id}/alerts`, f ? { listId, frequency: f } : { listId })
    setFreq(f)
    toast(f ? 'Alert on' : 'Alert off')
  })
  if (freq === null) return null
  return (
    <select aria-label="Alert me" className="list-alert" value={freq} disabled={set.busy} onChange={(e) => void set.run(e.target.value)}>
      <option value="">No alerts</option>
      <option value="now">Alert me at once</option>
      <option value="daily">Daily summary</option>
    </select>
  )
}

// ListSettings is the list's settings (full control): name, who reads and
// edits which items, submissions, content approval, the form, the columns
// in order, permissions, and deleting the list.
function ListSettings({ open, ctx, list, columns, onClose, onChanged, onPermissions }: {
  open: boolean; ctx: SpaceCtx; list: ListInfo; columns: Column[]; onClose: () => void; onChanged: () => void; onPermissions: () => void
}) {
  const [title, setTitle] = useState(list.title)
  const [description, setDescription] = useState(list.description)
  const [itemRead, setItemRead] = useState(list.itemRead)
  const [itemEdit, setItemEdit] = useState(list.itemEdit)
  const [allowSubmit, setAllowSubmit] = useState(list.allowSubmit)
  const [contentApproval, setContentApproval] = useState(list.contentApproval)
  const [intro, setIntro] = useState('')
  const [thanks, setThanks] = useState('')
  const [formCols, setFormCols] = useState<string[]>([])
  const [editing, setEditing] = useState<Column | undefined>()
  useEffect(() => {
    if (!open) return
    setTitle(list.title)
    setDescription(list.description)
    setItemRead(list.itemRead)
    setItemEdit(list.itemEdit)
    setAllowSubmit(list.allowSubmit)
    setContentApproval(list.contentApproval)
    setIntro(list.form.intro ?? '')
    setThanks(list.form.thanks ?? '')
    setFormCols(list.form.columns ?? [])
  }, [open, list])
  const save = useAction(async () => {
    await api('PUT', `/spaces/${ctx.space.id}/lists/${list.id}`, { title, description, itemRead, itemEdit, allowSubmit, contentApproval, form: { intro, thanks, columns: formCols } })
    toast('Saved')
    onChanged()
    onClose()
  })
  const del = useAction(async () => {
    if (!(await ask(`Delete ${list.title} and its items?`, 'Delete list'))) return
    await api('DELETE', `/spaces/${ctx.space.id}/lists/${list.id}`)
    await ctx.reloadContents()
    navigate(spaceHref(ctx.space.slug, '/contents'))
  })
  // move swaps a column with its neighbour by exchanging positions.
  const move = useAction(async (i: number, by: number) => {
    const a = columns[i]
    const b = columns[i + by]
    const put = (c: Column, position: number) => api('PUT', `/spaces/${ctx.space.id}/columns/${c.id}`, { title: c.title, required: c.required, settings: c.settings, position })
    await put(a, b.position)
    await put(b, a.position)
    onChanged()
  })
  const drop = useAction(async (c: Column) => {
    if (!(await ask(`Delete the column ${c.title} and its values?`, 'Delete column'))) return
    await api('DELETE', `/spaces/${ctx.space.id}/columns/${c.id}`)
    onChanged()
  })
  const settable = columns.filter((c) => c.kind !== 'calculated')
  // An empty list of questions means every settable column.
  const asked = (key: string) => formCols.length === 0 || formCols.includes(key)
  return (
    <Dialog open={open} title="List settings" onClose={onClose} wide>
      <form className="stack" onSubmit={(e: FormEvent) => { e.preventDefault(); void save.run() }}>
        <Field label="Name" required maxLength={100} value={title} onChange={(e) => setTitle(e.target.value)} />
        <Field label="Description" maxLength={1000} value={description} onChange={(e) => setDescription(e.target.value)} />
        <fieldset className="choice">
          <legend>Items people may read</legend>
          <label><input type="radio" name="item-read" checked={itemRead === 'all'} onChange={() => setItemRead('all')} />All items</label>
          <label><input type="radio" name="item-read" checked={itemRead === 'own'} onChange={() => setItemRead('own')} />Only their own</label>
        </fieldset>
        <fieldset className="choice">
          <legend>Items people may edit</legend>
          <label><input type="radio" name="item-edit" checked={itemEdit === 'all'} onChange={() => setItemEdit('all')} />All items</label>
          <label><input type="radio" name="item-edit" checked={itemEdit === 'own'} onChange={() => setItemEdit('own')} />Only their own</label>
        </fieldset>
        <label className="check-row"><input type="checkbox" checked={allowSubmit} onChange={(e) => setAllowSubmit(e.target.checked)} />Anyone who can read the list may add items</label>
        <label className="check-row"><input type="checkbox" checked={contentApproval} onChange={(e) => setContentApproval(e.target.checked)} />New and changed items need approval</label>
        <h3 className="list-settings-h">Form</h3>
        <div className="field">
          <label htmlFor="form-intro">Introduction</label>
          <textarea id="form-intro" className="space-textarea" rows={3} maxLength={5000} value={intro} onChange={(e) => setIntro(e.target.value)} />
        </div>
        <Field label="Thank-you message" maxLength={1000} value={thanks} onChange={(e) => setThanks(e.target.value)} />
        <fieldset className="choice">
          <legend>Questions</legend>
          {settable.map((c) => (
            <label key={c.key}><input type="checkbox" checked={asked(c.key) || c.required} disabled={c.required}
              onChange={(e) => {
                const all = formCols.length === 0 ? settable.map((x) => x.key) : formCols
                setFormCols(e.target.checked ? [...all, c.key] : all.filter((k) => k !== c.key))
              }} />{c.title}</label>
          ))}
        </fieldset>
        <h3 className="list-settings-h">Columns</h3>
        <ul className="list compact list-columns" aria-label="Columns">
          {columns.map((c, i) => (
            <li key={c.id}>
              <span className="list-main"><span className="list-text"><span className="list-title">{c.title}</span><span className="muted">{columnKinds.find((k) => k.kind === c.kind)?.name}{c.required ? ' · required' : ''}</span></span></span>
              <IconButton icon="arrowUp" label={`Move ${c.title} up`} type="button" disabled={i === 0 || move.busy} onClick={() => void move.run(i, -1)} />
              <IconButton icon="arrowDown" label={`Move ${c.title} down`} type="button" disabled={i === columns.length - 1 || move.busy} onClick={() => void move.run(i, 1)} />
              <IconButton icon="pencil" label={`Edit ${c.title}`} type="button" onClick={() => setEditing(c)} />
              {c.key !== 'title' && <IconButton icon="trash" label={`Delete ${c.title}`} type="button" onClick={() => void drop.run(c)} />}
            </li>
          ))}
        </ul>
        <ErrorText error={save.error ?? del.error ?? move.error ?? drop.error} />
        <div className="actions">
          <Button type="button" kind="danger" onClick={() => void del.run()} busy={del.busy}>Delete list</Button>
          <Button type="button" icon="shield" onClick={onPermissions}>Permissions</Button>
          <Button kind="primary" type="submit" busy={save.busy}>Save</Button>
        </div>
      </form>
      <ColumnDialog open={!!editing} onClose={() => setEditing(undefined)} at={{ path: `/spaces/${ctx.space.id}`, body: { listId: list.id }, self: list.id }} column={editing}
        lists={ctx.contents.lists} onSaved={onChanged} />
    </Dialog>
  )
}
