// Tables (internal/tables): one's own tables and those shared with one,
// as Microsoft Lists and Airtable. Home is a quiet list of tables with a
// New button; a table opens as its grid (TableView), which a space's list
// uses too.
//
// Routes: /tables (Home), /tables/<id>?view=<view>.
import { lazy, Suspense, useState } from 'react'
import type { ScreenProps } from '../../shell/modules'
import { useData } from '../../lib/data'
import { Link, match, navigate, useSearch } from '../../lib/router'
import { useUsable } from '../../lib/usable'
import { Icon } from '../../ui/icons'
import { AppFrame } from '../../ui/layout'
import { useRows } from '../../ui/find'
import { Button, Dialog, Empty, ErrorText, Field, Loading, Page, useAction } from '../../ui/ui'
import { NotNow } from '../../ui/waiting'
import { tableHref, tapi, type TableEdit } from './tapi'
import { TableView } from './TableView'

// The import dialog loads when it is first opened.
const TableImport = lazy(() => import('./TableImport'))

export default function Tables({ path }: ScreenProps) {
  const route = match('/tables/:id', path)
  const search = useSearch()
  if (route) {
    const view = Number(new URLSearchParams(search).get('view')) || 0
    return (
      <AppFrame className="tables-frame">
        <TableView id={Number(route.id)} view={view} onView={(v) => navigate(tableHref(Number(route.id), v), true)} onGone={() => navigate('/tables')} />
      </AppFrame>
    )
  }
  return <AppFrame className="tables-frame"><Home /></AppFrame>
}

const when = new Intl.DateTimeFormat(undefined, { dateStyle: 'medium' })
type Template = NonNullable<TableEdit['template']>
const templates: { id: Template; name: string }[] = [
  { id: 'custom', name: 'Blank' }, { id: 'tasks', name: 'Tasks' }, { id: 'issues', name: 'Issues' },
  { id: 'contacts', name: 'Contacts' }, { id: 'events', name: 'Events' }, { id: 'links', name: 'Links' },
]

// Home lists the tables one reaches, newest change first.
function Home() {
  const { data, error, reload } = useData(() => tapi.tables(), [], 'tables:all')
  useUsable(data !== null || !!error)
  const [making, setMaking] = useState(false)
  const [importing, setImporting] = useState(false)
  const pages = useRows(data, (t) => t.title, 'Search tables')
  return (
    <Page title="Tables" action={<><Button icon="upload" onClick={() => setImporting(true)}>Import</Button><Button kind="primary" icon="plus" onClick={() => setMaking(true)}>New</Button></>}>
      {error ? <NotNow error={error} retry={reload} /> : !data ? <Loading /> : data.length === 0 ? <Empty icon="table" text="No tables" /> : (<>
        {pages.find}
        <ul className="tables-list" aria-label="Tables">
          {pages.rows.map((t) => (
            <li key={t.id}>
              <Link className="tables-item" href={tableHref(t.id)}>
                <span className="tables-icon" aria-hidden><Icon name="table" /></span>
                <span className="tables-name">{t.title}</span>
                <span className="tables-meta muted">{t.level === 'full' ? '' : 'Shared · '}{new Intl.NumberFormat().format(t.rows)} {t.rows === 1 ? 'row' : 'rows'}</span>
                <span className="tables-meta muted">{when.format(new Date(t.modifiedAt))}</span>
              </Link>
            </li>
          ))}
        </ul>
        {pages.pager}
      </>)}
      <NewTable open={making} onClose={() => setMaking(false)} />
      {importing && <Suspense fallback={null}><TableImport open onClose={() => setImporting(false)} onOpen={(t) => navigate(tableHref(t))} /></Suspense>}
    </Page>
  )
}

function NewTable({ open, onClose }: { open: boolean; onClose: () => void }) {
  const [title, setTitle] = useState('')
  const [template, setTemplate] = useState<Template>('custom')
  const make = useAction(async () => {
    const t = await tapi.create({ title, template })
    navigate(tableHref(t.id))
  })
  return (
    <Dialog open={open} title="New table" onClose={onClose}>
      <form className="stack" onSubmit={(e) => { e.preventDefault(); void make.run() }}>
        <Field label="Name" required maxLength={100} value={title} onChange={(e) => setTitle(e.target.value)} autoFocus />
        <div className="field">
          <label htmlFor="table-template">Start from</label>
          <select id="table-template" value={template} onChange={(e) => setTemplate(e.target.value as typeof template)}>
            {templates.map((t) => <option key={t.id} value={t.id}>{t.name}</option>)}
          </select>
        </div>
        <ErrorText error={make.error} />
        <div className="actions"><Button kind="primary" type="submit" busy={make.busy}>Create</Button></div>
      </form>
    </Dialog>
  )
}
