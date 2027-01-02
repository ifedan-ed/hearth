// An archive's contents in its details pane, read without extracting it
// (internal/archives Contents: the directory, never the files). Rows
// select as every list does (ui/selection); Extract takes the chosen
// items, or everything. A RAR whose names are encrypted asks for its
// password first. Links and names that would land outside the folder
// are listed, marked, and never extracted.
import { lazy, Suspense, useMemo, useState, type FormEvent } from 'react'
import { ApiError } from '../../../api/client'
import type { DetailSectionProps } from '../../../shell/modules'
import { Icon } from '../../../ui/icons'
import { arraySource, SelectBox, SelectionBar, useSelection, type BarAction } from '../../../ui/selection'
import { Button, ErrorText, Loading, useAction } from '../../../ui/ui'
import { PasswordField } from '../../../ui/rarer'
import { NotNow } from '../../../ui/waiting'
import { useData } from '../../../lib/data'
import { size } from '../paths'
import { archivesApi, type Listing } from './api'
import { withFolders } from './folders'
import './archives.css'

const ExtractDialog = lazy(() => import('./Extract').then((m) => ({ default: m.ExtractDialog })))

export function ContentsSection({ item }: DetailSectionProps) {
  const [password, setPassword] = useState('')
  const [opened, setOpened] = useState<Listing | null>(null)
  const { data, error, reload } = useData(() => archivesApi.contents(item.path), [item.path, item.etag])
  const open = useAction(async (e: FormEvent) => {
    e.preventDefault()
    const l = await archivesApi.contents(item.path, password)
    if (l.needsPassword) throw new ApiError(403, 'archive_wrong_password', 'Wrong password')
    setOpened(l)
  })
  const list = opened ?? data
  if (error) return <NotNow error={error} retry={reload} />
  if (!list) return <Loading />
  if (list.needsPassword) {
    return (
      <form className="stack" onSubmit={(e) => void open.run(e)}>
        <PasswordField label="Password" value={password} required autoComplete="off" onChange={(e) => setPassword(e.target.value)} />
        <ErrorText error={open.error} />
        <div className="actions"><Button kind="primary" type="submit" busy={open.busy}>Open</Button></div>
      </form>
    )
  }
  return <Entries item={item} list={list} password={opened ? password : ''} />
}

function Entries({ item, list, password }: { item: DetailSectionProps['item']; list: Listing; password: string }) {
  const rows = useMemo(() => withFolders(list.items.filter((r) => r.path !== '')), [list])
  const skipped = list.items.length - rows.length + rows.filter((r) => r.skipped).length
  const source = useMemo(() => arraySource(rows, (r) => r.path), [rows])
  // Nothing in an archive opens: a click on a row selects it.
  const sel = useSelection({ source, version: rows })
  const [extract, setExtract] = useState<string[] | null>(null)
  const chosen = rows.filter((r) => sel.keys.has(r.path)).map((r) => r.path)
  const actions: BarAction[] = [{ label: 'Extract', icon: 'unarchive', run: () => setExtract(chosen) }]
  return (
    <div className="stack arc-contents">
      <div className="arc-head">
        <span className="muted">{rows.length}{list.partial ? '+' : ''} items · {size(list.bytes)}{list.encrypted && <> · <Icon name="lock" size={14} label="Encrypted" /></>}</span>
        <Button icon="unarchive" onClick={() => setExtract([])}>Extract all</Button>
      </div>
      <SelectionBar sel={sel} actions={actions} label="Selection" />
      <div className="arc-list" role="listbox" aria-label="Contents" {...sel.listProps}>
        {rows.map((r, i) => {
          const depth = r.path.split('/').length - 1
          return (
            <div key={r.path} role="option" {...sel.rowProps(i)} className={`arc-row${r.skipped ? ' arc-skipped' : ''}`} onClick={() => sel.toggle(i)}
              style={{ paddingInlineStart: `calc(8px + ${depth} * 16px)` }}>
              <span className="sel-slot arc-icon"><Icon name={r.dir ? 'folder' : r.encrypted ? 'lock' : 'file'} size={18} /><SelectBox sel={sel} i={i} label={r.path} /></span>
              <span className="arc-name" title={r.path}>{r.path.split('/').pop()}</span>
              <span className="arc-size muted">{r.skipped ? 'Not extracted' : r.dir ? '' : r.size >= 0 ? size(r.size) : ''}</span>
            </div>
          )
        })}
      </div>
      {skipped > 0 && <span className="muted small">{skipped} not extracted</span>}
      {extract && (
        <Suspense fallback={null}>
          <ExtractDialog items={[item]} entries={extract.length ? extract : undefined} password={password} encrypted={list.encrypted}
            onDone={() => {}} onClose={() => { setExtract(null); sel.clear() }} />
        </Suspense>
      )}
    </div>
  )
}
