// A document library, as SharePoint's, in Hearth's frame: the folder's
// files through one of the library's views (columns, filters, sort,
// grouping), with upload, new folder, columns, views, alerts and the
// library's settings; a file's sidebar holds its properties, check-out and
// check-in, approval, hold, versions and sign-offs. Every rule is the
// server's (internal/spaces/libraries.go): the screen hides what one's
// level could not do and shows the server's own message when it refuses
// (a check-out, a hold, retention).
import { Fragment, Suspense, useEffect, useMemo, useRef, useState, type FormEvent, type ReactNode } from 'react'
import { api, ApiError } from '../../api/client'
import { useFileDrop } from '../../lib/filedrop'
import { DropOverlay } from '../../ui/dropzone'
import { captureDrop } from '../files/dropcapture'
import { signature, usePlace } from '../files/place'
import { fromDrop, fromInput, type Picked, type Source } from '../files/uploads'
import { useData } from '../../lib/data'
import { kept, useKept } from '../../lib/kept'
import { arrival, navigate, useSearch } from '../../lib/router'
import { useUsable } from '../../lib/usable'
import { useRegistry } from '../../shell/registry'
import { Icon, type IconName } from '../../ui/icons'
import { AppSidebar } from '../../ui/layout'
import { arraySource, SelectionBar, SelectMark, useBarAtFoot, useSelection, type BarAction } from '../../ui/selection'
import { NoAccess } from '../../shell/noaccess'
import { useRows } from '../../ui/find'
import { ask, Badge, Button, Dialog, Empty, ErrorText, Field, IconButton, Loading, toast, useAction } from '../../ui/ui'
import { filesApi, P, type Item } from '../files/fapi'
import { isPDF } from '../../modules/pdf'
import { iconOf, isArchive, kindOf, size } from '../files/paths'
import { openerFor } from '../files/LinkedFile'
import { selectFileName, selectFolderName } from '../files/selectName'
import { ColumnDialog, formatValue, groupItems, ValueView, ValuesForm, ViewDialog, type Names } from '../tables/columns'
import { AlertButton } from './alerts'
import OpenDoc from './OpenDoc'
import { SpacePermissionsDialog } from './perms'
import { requestHref, requests } from '../signing/request'
import { can, docQuery, docURL, libraryBuiltIns, libraryHref, previewURL, reviewETag, uploadDoc, type Approval, type Column, type Doc, type Folder, type Library, type SpaceView } from './sapi'
import { SpacePage, type SpaceCtx } from './SpacesScreen'
import { NotNow, refused, steady } from './steady'
import './library.css'
import '../../ui/kinds.css'
import '../../ui/shared.css'

// asItem is a library's file as the openers judge one, to know from the
// list whether anything shows it.
const asItem = (d: Doc, approved: boolean): Item => ({
  id: d.id, name: d.name, path: d.path, isDir: d.isDir, size: d.size, mtime: d.mtime, mime: d.mime, etag: d.etag ?? '',
  permissions: P.read, favourite: false, tags: [], comments: 0, preview: false, approved,
})

// mayRequest: others are asked to sign what one may share: a library's
// files with full control, or by editing where the space lets members
// share (internal/spaces permOf, which the server holds to).
const mayRequest = (ctx: SpaceCtx, lib: Library, d: Doc) =>
  requests() && isPDF(d.name) && !d.isDir && (can(lib.level, 'full') || (can(lib.level, 'edit') && ctx.space.membersShare))

const when = new Intl.DateTimeFormat(undefined, { dateStyle: 'medium', timeStyle: 'short' })

// joinPath puts a name in a folder ("/" + "a.txt" -> "/a.txt").
const joinPath = (dir: string, name: string) => (dir === '/' ? '' : dir) + '/' + name

type LibraryRoute = { ctx: SpaceCtx; libraryId: number; path: string; file?: string }

// Keep the chosen view across folders. A folder's rows and open document
// belong to that folder alone, including while its successor is loading.
export default function LibraryScreen(props: LibraryRoute) {
  // Coming back from an editor's own page (Office) finds the view as it
  // was; any other visit starts with the library's default.
  const [viewId, setViewId] = useKept('view', 0)
  return <LibraryFolder key={props.path} {...props} viewId={viewId} setViewId={setViewId} />
}

// Consume a deep link before the viewer takes a phone's history entry.
// Refreshing the folder after closing must not reopen the previous file.
function clearFileLink() {
  const q = new URLSearchParams(location.search)
  if (!q.has('file')) return
  q.delete('file')
  q.delete('expectedFileId')
  q.delete('expectedEtag')
  q.delete('details')
  const search = q.toString()
  navigate(location.pathname + (search ? '?' + search : '') + location.hash, true, true)
}

function LibraryFolder({ ctx, libraryId, path, file, viewId, setViewId }: LibraryRoute & {
  viewId: number; setViewId: (id: number) => void
}) {
  const { space } = ctx
  const registry = useRegistry()
  const search = useSearch()
  const folder = useData(() => steady(() => api<Folder>('GET', `/spaces/${space.id}/libraries/${libraryId}?path=${encodeURIComponent(path)}${viewId ? `&view=${viewId}` : ''}`)), [libraryId, path, viewId], `spaces:library:${libraryId}:${viewId}:${path}`)
  const f = folder.data
  // strict: opened by a link that names the revision, so only that one shows.
  const [open, setOpen] = useState<{ doc: Doc; folder: Folder; details?: boolean; strict?: boolean }>()
  // The revision an approver opened, come back to (choose, below).
  useEffect(() => {
    const { reviewed } = kept()
    kept().reviewed = ''
    if (arrival() === 'pop' && reviewed) navigate(reviewed as string, true, true)
  }, [])
  const [dialog, setDialog] = useState<'' | 'folder' | 'column' | 'view' | 'newview' | 'settings' | 'perms'>('')
  // A link can point outside the current view's filter. Resolve it through
  // the library grant, then keep the id and review revision through each
  // listing refresh. Details must refer to the bytes the reviewer saw.
  useEffect(() => {
    if (!f || folder.error || (!file && (!open || open.folder === f))) return
    // A viewer or editor over the list keeps what it opened: a refresh of
    // the folder must not close it on unsaved words. Its close reads the
    // folder again, and its Details name the version it showed.
    if (!file && !open?.details) return
    const name = file || open?.doc.name
    if (!name) return
    const wanted = joinPath(f.path, name)
    const link = file ? new URLSearchParams(search) : undefined
    const expected = link ? link.get('expectedFileId') : String(open?.doc.id)
    const tag = link ? link.get('expectedEtag') : open && reviewETag(open.doc)
    const address = location.href
    let active = true
    const show = (doc?: Doc) => {
      if (!active || location.href !== address) return
      if (file) clearFileLink()
      if (!doc || doc.isDir || doc.path !== wanted || (expected !== null && String(doc.id) !== expected)) {
        setOpen(undefined)
        toast('Document unavailable')
        return
      }
      if (tag !== null && reviewETag(doc) !== tag) {
        setOpen(undefined)
        toast('The document changed. Open it again to review the new version.')
        return
      }
      setOpen({ doc, folder: f, details: link ? link.get('details') === '1' : open?.details, strict: !!tag })
    }
    const listed = f.items.find((d) => d.name === name)
    if (listed || name.includes('/') || name === '.' || name === '..') show(listed)
    else {
      const q = new URLSearchParams({ path: wanted })
      if (expected !== null) q.set('expectedFileId', expected)
      if (tag) q.set('expectedEtag', tag)
      steady(() => api<Doc>('GET', `/spaces/${space.id}/libraries/${libraryId}/doc?${q}`)).then(show, (e) => {
        if (refused(e)) return show()
        if (active) toast('The document could not be loaded just now')
      })
    }
    return () => { active = false }
  }, [file, search, libraryId, space.id, f, folder.error, open])
  useUsable(folder.data !== null || !!folder.error)
  // Files and folders dropped anywhere on the library go into the folder
  // shown, through the Uploader (which binds its send here).
  const sendDropped = useRef<((src: Source) => void) | null>(null)
  const zone = useFileDrop((dt) => sendDropped.current?.(fromDrop(captureDrop(dt))), !!folder.data && can(folder.data.library.level, 'edit'))

  // Where the list was left, for Back and an editor's way back.
  const rows = useRef<Doc[]>([])
  const listed = useMemo(() => signature((f?.items ?? []).map((d) => d.id), String(viewId)), [f, viewId])
  const place = usePlace({ list: `library:${libraryId}:${path}`, sig: listed, ready: !!f, version: f })

  if (folder.error && !refused(folder.error) && !f) return <SpacePage title="Library"><NotNow retry={folder.reload} /></SpacePage>
  if (folder.error && refused(folder.error)) return <NoAccess what="file" />
  if (!f) return <Loading />
  const lib = f.library
  const view = f.views.find((v) => v.id === f.viewId)
  const names: Names = { people: f.people, lookups: f.lookups }
  const edit = can(lib.level, 'edit')
  const full = can(lib.level, 'full')
  const viewing = !file && open && !open.details ? open : undefined
  const openDoc = !file && open?.details && (open.folder === f ? open.doc : f.items.find((d) =>
    d.id === open.doc.id && d.path === open.doc.path && !d.isDir && reviewETag(d) === reviewETag(open.doc)))
  // A file waiting for approval opens only as the revision selected.
  const review = !!viewing && lib.contentApproval && viewing.doc.approval === 'pending'
  const here = libraryHref(space.slug, libraryId, f.path)
  const reload = () => void folder.reload()
  const opens = (doc: Doc) => !!openerFor(registry, asItem(doc, lib.contentApproval && !edit))
  const go = (p: string) => navigate(libraryHref(space.slug, libraryId, p))
  const choose = (doc: Doc) => {
    if (doc.isDir) return go(doc.path)
    clearFileLink()
    place.leave(doc.id)
    // An approver comes back from an editor's own page to its details,
    // bound to that revision: what they decide on is what they read.
    kept().reviewed = full && lib.contentApproval && doc.approval === 'pending'
      ? `${here}${here.includes('?') ? '&' : '?'}file=${encodeURIComponent(doc.name)}&expectedFileId=${doc.id}&expectedEtag=${encodeURIComponent(reviewETag(doc) ?? '')}&details=1`
      : ''
    setOpen({ doc, folder: f, details: !opens(doc) })
  }

  return (
    <SpacePage wide title={lib.title} actions={
      <>
        <AlertButton space={space.id} target={{ libraryId }} />
        {full && <IconButton icon="shield" label="Library permissions" onClick={() => setDialog('perms')} />}
        {full && <IconButton icon="settings" label="Library settings" onClick={() => setDialog('settings')} />}
      </>
    }>
      <div className="lib-drop" {...zone.area}>
      {zone.over !== null && <DropOverlay text={`Upload to ${f.path === '/' ? lib.title : lib.title + ' › ' + f.path.split('/').filter(Boolean).join(' › ')}`} />}
      <DocTable folder={f.path} docs={f.items} columns={f.columns} view={view} names={names} openName={(openDoc || viewing?.doc)?.name} rows={rows} onDetails={(doc) => setOpen({ doc, folder: f, details: true })} space={space.id} lib={libraryId} edit={edit} onChanged={reload}
        request={(doc) => mayRequest(ctx, lib, doc)} onOpen={choose} head={(enter) => <>
      <div className="lib-tools" role="toolbar" aria-label="Library actions">
        {edit && <Uploader space={space.id} lib={libraryId} folder={f.path} onDone={reload} bind={(fn) => { sendDropped.current = fn }} />}
        {edit && <Button icon="folderPlus" onClick={() => setDialog('folder')}>New folder</Button>}
        {full && <Button icon="columnAdd" onClick={() => setDialog('column')}>Add column</Button>}
        <span className="lib-viewbar">
          <select aria-label="View" value={f.viewId ?? 0} onChange={(e) => setViewId(Number(e.target.value))}>
            {f.views.map((v) => <option key={v.id} value={v.id}>{v.title}</option>)}
          </select>
          {full && view && <IconButton icon="pencil" label="Edit view" onClick={() => setDialog('view')} />}
          {full && <IconButton icon="plus" label="Create view" onClick={() => setDialog('newview')} />}
          {enter && <IconButton icon="select" label="Select" onClick={enter} />}
        </span>
      </div>
      <Crumbs title={lib.title} path={f.path} go={go} />
      {lib.hold && <p className="lib-note"><Icon name="hold" size={16} />On hold</p>}
      </>} />
      </div>
      {viewing && (
        <OpenDoc key={viewing.doc.id} doc={viewing.doc} docs={rows.current} strict={review || !!viewing.strict}
          onNone={() => setOpen({ ...viewing, details: true })}
          onClose={(id) => { kept().reviewed = ''; setOpen(undefined); place.again(id); reload() }}
          onDetails={(id, etag) => {
            const doc = f.items.find((d) => d.id === id) ?? (id === viewing.doc.id ? viewing.doc : undefined)
            setOpen(doc && { doc: { ...doc, etag, ...(edit ? { reviewEtag: etag } : {}) }, folder: f, details: true })
            // Saved from the viewer: the list's row, and what the details
            // are bound to, are the new version.
            if (doc?.etag !== etag) reload()
          }}
          onChanged={() => { kept().reviewed = ''; setOpen(undefined); toast('The document changed. Open it again to review the new version.'); reload() }} />
      )}
      {openDoc && (
        <DocSidebar key={openDoc.id} ctx={ctx} lib={lib} doc={openDoc} columns={f.columns} names={names} folder={f.path}
          onOpen={opens(openDoc) ? () => choose(openDoc) : undefined}
          onClose={() => setOpen(undefined)} onChanged={reload} onGone={() => { setOpen(undefined); reload() }} />
      )}
      <NewFolder open={dialog === 'folder'} onClose={() => setDialog('')} space={space.id} lib={libraryId} folder={f.path} onDone={reload} />
      <ColumnDialog open={dialog === 'column'} onClose={() => setDialog('')} at={{ path: `/spaces/${space.id}`, body: { libraryId } }}
        lists={ctx.contents.lists} onSaved={() => void reload()} />
      <ViewDialog open={dialog === 'view' || dialog === 'newview'} onClose={() => setDialog('')} at={{ path: `/spaces/${space.id}`, body: { libraryId } }}
        view={dialog === 'view' ? view : undefined} columns={f.columns} builtIns={libraryBuiltIns}
        onSaved={(v: SpaceView) => {
          // A view picked anew loads through viewId's change; reloading
          // here too would fetch the old view alongside it.
          if (v.id === viewId) reload()
          else setViewId(v.id)
        }} />
      {dialog === 'settings' && <LibrarySettings ctx={ctx} lib={lib} onClose={() => setDialog('')} onSaved={reload} />}
      <SpacePermissionsDialog open={dialog === 'perms'} onClose={() => setDialog('')} space={space.id} object={{ kind: 'library', id: libraryId }} title={lib.title} />
    </SpacePage>
  )
}

// Crumbs is the folder's place in the library.
function Crumbs({ title, path, go }: { title: string; path: string; go: (p: string) => void }) {
  const parts = path.split('/').filter(Boolean)
  // At the library's top its name is the page's heading already.
  if (parts.length === 0) return null
  return (
    <nav className="lib-crumbs" aria-label="Folder">
      <button type="button" onClick={() => go('/')} aria-current={parts.length === 0 ? 'page' : undefined}>{title}</button>
      {parts.map((p, i) => (
        <Fragment key={i}>
          <Icon name="chevron" size={16} />
          <button type="button" onClick={() => go('/' + parts.slice(0, i + 1).join('/'))} aria-current={i === parts.length - 1 ? 'page' : undefined}>{p}</button>
        </Fragment>
      ))}
    </nav>
  )
}

// shownColumns is the view's columns as headers: built-ins and custom
// columns, the name always first.
function shownColumns(view: SpaceView | undefined, columns: Column[]): { key: string; title: string; col?: Column }[] {
  const keys = view?.columns.length ? view.columns : ['name', 'modified', 'size', ...columns.map((c) => c.key)]
  const out: { key: string; title: string; col?: Column }[] = []
  for (const k of keys) {
    const col = columns.find((c) => c.key === k)
    if (col) out.push({ key: k, title: col.title, col })
    else if (libraryBuiltIns[k]) out.push({ key: k, title: libraryBuiltIns[k] })
  }
  const name = out.findIndex((c) => c.key === 'name')
  if (name > 0) out.unshift(...out.splice(name, 1))
  if (name < 0) out.unshift({ key: 'name', title: 'Name' })
  return out
}

// DocTable lists the folder's files through the view, grouped where the
// view groups. On a phone only the name and its state remain. Files select
// as in every list (ui/selection), in the order shown; while selecting on
// a computer the selection bar stands where the library's tools (head)
// were.
function DocTable({ folder, docs, columns, view, names, openName, rows, request, onOpen, onDetails, head, space, lib, edit, onChanged }: {
  folder: string; docs: Doc[]; columns: Column[]; view?: SpaceView; names: Names; openName?: string; onOpen: (d: Doc) => void
  // A file opens on a click, a document in its editor's own page, so its
  // details have a button of their own on the row.
  onDetails: (d: Doc) => void
  // request says whether others may be asked to sign the file.
  request: (d: Doc) => boolean
  // rows is given the files in the order shown, for a viewer's Next.
  rows: { current: Doc[] }
  head: (enter?: () => void) => ReactNode; space: number; lib: number; edit: boolean; onChanged: () => void
}) {
  const cols = shownColumns(view, columns)
  const groupCol = columns.find((c) => c.key === view?.groupBy)
  const all = groupItems(docs, view?.groupBy ?? '', (d) => {
    if (view?.groupBy === 'name') return d.name
    if (view?.groupBy === 'size') return size(d.size)
    if (view?.groupBy === 'modified') return when.format(new Date(d.mtime))
    return groupCol ? formatValue(groupCol, d.data[groupCol.key], names) || '(empty)' : ''
  })
  // The rows in the order shown (groups one after another), for ranges.
  const whole = useMemo(() => all.flatMap((g) => g.rows), [docs, view, columns])
  const pages = useRows(whole, (d) => d.name, 'Search this folder', { of: folder })
  rows.current = pages.found
  const order = pages.rows
  const groups = all.map((g) => ({ ...g, count: g.rows.length, rows: g.rows.filter((d) => order.includes(d)) })).filter((g) => g.rows.length > 0)
  const { found } = pages
  const index = useMemo(() => new Map(found.map((d, i) => [d.id, i])), [found])
  const source = useMemo(() => arraySource(found, (d) => d.id), [found])
  const sel = useSelection({ source, version: found, reset: folder, paged: pages.paged, open: (i) => onOpen(found[i]) })
  const foot = useBarAtFoot()
  const chosen = found.filter((d) => sel.keys.has(d.id))
  const actions: BarAction[] = [
    { label: 'Download', icon: 'download', hidden: chosen.length !== 1 || chosen[0].isDir, run: () => { location.href = docURL(space, lib, chosen[0], true) } },
    { label: 'Request signatures', icon: 'signature', hidden: chosen.length !== 1 || !request(chosen[0]), run: () => navigate(requestHref(chosen[0].id)) },
    { label: 'Delete', icon: 'trash', danger: true, hidden: !edit, run: async () => {
      if (!(await ask(`Delete ${chosen.length === 1 ? chosen[0].name : `${chosen.length} items`}?`, 'Delete'))) return
      let failed = 0
      for (const d of chosen) await api('DELETE', `/spaces/${space}/libraries/${lib}/content?${docQuery(d)}`).catch(() => failed++)
      toast(failed ? `${failed} could not be deleted` : 'Deleted')
      sel.clear()
      onChanged()
    } },
  ]
  const bar = <SelectionBar sel={sel} actions={actions} label="Selection" />
  if (docs.length === 0) return <>{head()}<Empty icon="library" text="No files" /></>
  return (
    <>
    {sel.selecting && !foot ? <div className="lib-selbar">{bar}</div> : <>{head(sel.enter)}{bar}</>}
    {pages.find}
    <div className="lib-table-wrap">
      <table className="lib-table" role="grid" aria-label="Files" {...sel.listProps}>
        <thead>
          <tr>{cols.map((c) => <th key={c.key} className={c.key === 'name' ? 'c-name' : `c-more${c.key === 'size' ? ' num' : ''}`}>{c.title}</th>)}<th className="c-act" aria-label="Details" /></tr>
        </thead>
        {groups.map((g, gi) => (
          <tbody key={gi}>
            {g.name && <tr className="lib-group"><th colSpan={cols.length + 1}>{groupCol?.title ?? libraryBuiltIns[view!.groupBy]}: {g.name} <span className="muted">({g.count})</span></th></tr>}
            {g.rows.map((d) => { const i = index.get(d.id) ?? 0; return (
              <tr key={d.id} data-place={d.id} {...sel.rowProps(i)} className={d.name === openName ? 'selected' : undefined} aria-current={d.name === openName || undefined} onClick={() => onOpen(d)}>
                {cols.map((c) => c.key === 'name' ? (
                  <td key="name" className="c-name">
                    <span className="lib-cell">
                      <span className={`lib-icon sel-slot ${kindOf(d.mime, d.isDir)}`}>
                        <Icon name={iconOf(d.mime, d.isDir)} />
                        <SelectMark on={sel.keys.has(d.id)} tab={sel.focus === i} label={d.name} onPick={(shift) => (shift ? sel.extendTo(i) : sel.toggle(i))} />
                      </span>
                      <button type="button" className="lib-name" tabIndex={-1} onClick={(e) => { e.stopPropagation(); onOpen(d) }}>
                        <span className="lib-name-text">{d.name}</span>
                      </button>
                      <DocState doc={d} />
                    </span>
                  </td>
                ) : (
                  <td key={c.key} className={`c-more${c.key === 'size' ? ' num' : ''}`}>
                    {c.key === 'modified' ? when.format(new Date(d.mtime)) : c.key === 'size' ? (d.isDir ? '' : size(d.size))
                      : c.col ? <ValueView col={c.col} value={d.data[c.key]} names={names} /> : null}
                  </td>
                ))}
                <td className="c-act">
                  {!d.isDir && <IconButton type="button" icon="info" label="Details" onClick={(e) => { e.stopPropagation(); onDetails(d) }} />}
                </td>
              </tr>
            ) })}
          </tbody>
        ))}
      </table>
    </div>
    {pages.pager}
    </>
  )
}

// DocState marks a file checked out, waiting for approval, rejected or
// held.
function DocState({ doc }: { doc: Doc }) {
  if (!doc.checkedOutBy && !doc.hold && doc.approval !== 'pending' && doc.approval !== 'rejected') return null
  return (
    <span className="lib-state">
      {doc.checkedOutBy ? <span className="lib-flag" role="img" title={`Checked out by ${doc.checkedOutName}`} aria-label={`Checked out by ${doc.checkedOutName}`}><Icon name="checkOut" size={18} /></span> : null}
      {doc.approval === 'pending' && <Badge tone="warn">Pending</Badge>}
      {doc.approval === 'rejected' && <Badge>Rejected</Badge>}
      {doc.hold && <span className="lib-flag" role="img" title="On hold" aria-label="On hold"><Icon name="hold" size={18} /></span>}
    </span>
  )
}

// Uploader sends the files picked or dropped (a dropped folder walked as
// it goes, its folders made, empty ones too), one after another through
// the library's own upload (approval and columns apply), with progress.
// bind hands the screen its send, for drops anywhere on the library.
function Uploader({ space, lib, folder, onDone, bind }: { space: number; lib: number; folder: string; onDone: () => void; bind: (send: (src: Source) => void) => void }) {
  const input = useRef<HTMLInputElement>(null)
  const [progress, setProgress] = useState('')
  const send = useAction(async (src: Source) => {
    let done = 0
    let total = 0
    const files: Picked[] = []
    const dirs: string[] = []
    // The walk hands over folders and files; folders are made first, in
    // the order met (a parent before what is in it).
    await src.walk((f, d) => { files.push(...f); dirs.push(...d); total += f.length }, new AbortController().signal)
    try {
      for (const d of dirs) {
        await api('POST', `/spaces/${space}/libraries/${lib}/folders`, { path: joinPath(folder, d) }).catch((e) => { if (!(e instanceof ApiError && e.status === 409)) throw e })
      }
      for (const p of files) {
        setProgress(`${++done}/${total}`)
        await uploadDoc(space, lib, joinPath(folder, p.rel), p.file)
      }
      if (total) toast(total === 1 ? `${files[0].file.name} uploaded` : `${total} files uploaded`)
    } finally {
      setProgress('')
      onDone()
    }
  })
  useEffect(() => bind((src) => void send.run(src)))
  return (
    <>
      <Button kind="primary" icon="upload" busy={send.busy} onClick={() => input.current?.click()}>{progress ? `Uploading ${progress}` : 'Upload'}</Button>
      <input ref={input} type="file" multiple hidden aria-label="Files to upload" onChange={(e) => {
        const list = [...(e.target.files ?? [])]
        e.target.value = ''
        if (list.length) void send.run(fromInput(list))
      }} />
      {send.error ? <div className="lib-upload-error"><ErrorText error={send.error} /></div> : null}
    </>
  )
}

function NewFolder({ open, onClose, space, lib, folder, onDone }: { open: boolean; onClose: () => void; space: number; lib: number; folder: string; onDone: () => void }) {
  const [name, setName] = useState('')
  useEffect(() => { if (open) setName('') }, [open])
  const make = useAction(async () => {
    if (name.includes('/')) throw new ApiError(422, 'name', 'A name cannot hold "/"')
    await api('POST', `/spaces/${space}/libraries/${lib}/folders`, { path: joinPath(folder, name.trim()) })
    onDone()
    onClose()
  })
  return (
    <Dialog open={open} title="New folder" onClose={onClose}>
      <form className="stack" onSubmit={(e: FormEvent) => { e.preventDefault(); void make.run() }}>
        <Field label="Name" required maxLength={250} value={name} onChange={(e) => setName(e.target.value)} autoFocus />
        <ErrorText error={make.error} />
        <div className="actions"><Button kind="primary" type="submit" busy={make.busy}>Create</Button></div>
      </form>
    </Dialog>
  )
}

// LibrarySettings changes the library (full control), or deletes it.
function LibrarySettings({ ctx, lib, onClose, onSaved }: { ctx: SpaceCtx; lib: Library; onClose: () => void; onSaved: () => void }) {
  const [e, setE] = useState({ title: lib.title, description: lib.description, requireCheckout: lib.requireCheckout, contentApproval: lib.contentApproval,
    showInFiles: lib.showInFiles, retentionDays: lib.retentionDays, hold: lib.hold })
  const base = `/spaces/${ctx.space.id}/libraries/${lib.id}`
  const save = useAction(async () => {
    await api<Library>('PUT', base, e)
    await ctx.reloadContents()
    onSaved()
    onClose()
  })
  const del = useAction(async () => {
    if (!(await ask(`Delete ${lib.title} and every file in it?`, 'Delete library'))) return
    await api('DELETE', base)
    await ctx.reloadContents()
    navigate(`/spaces/${ctx.space.slug}/contents`)
  })
  const check = (k: 'requireCheckout' | 'contentApproval' | 'showInFiles' | 'hold', label: string) => (
    <label className="check-row"><input type="checkbox" checked={e[k]} onChange={(x) => setE({ ...e, [k]: x.target.checked })} />{label}</label>
  )
  return (
    <Dialog open title="Library settings" onClose={onClose}>
      <form className="stack" onSubmit={(x: FormEvent) => { x.preventDefault(); void save.run() }}>
        <Field label="Name" required maxLength={100} value={e.title} onChange={(x) => setE({ ...e, title: x.target.value })} />
        <Field label="Description" maxLength={1000} value={e.description} onChange={(x) => setE({ ...e, description: x.target.value })} />
        {check('requireCheckout', 'Require check-out')}
        {check('contentApproval', 'Content approval')}
        {check('showInFiles', 'Show in Files')}
        {check('hold', 'Hold')}
        <Field label="Retention (days)" type="number" min={0} max={36500} value={e.retentionDays}
          onChange={(x) => setE({ ...e, retentionDays: Number(x.target.value) || 0 })} />
        <ErrorText error={save.error ?? del.error} />
        <div className="actions">
          <Button type="button" kind="danger" onClick={() => void del.run()} busy={del.busy}>Delete library</Button>
          <Button kind="primary" type="submit" busy={save.busy}>Save</Button>
        </div>
      </form>
    </Dialog>
  )
}

// DocSidebar is a file's details: properties and actions, versions and
// approvals.
function DocSidebar({ ctx, lib, doc, columns, names, folder, onOpen, onClose, onChanged, onGone }: {
  ctx: SpaceCtx; lib: Library; doc: Doc; columns: Column[]; names: Names; folder: string
  onOpen?: () => void; onClose: () => void; onChanged: () => void; onGone: () => void
}) {
  const [tab, setTab] = useState('details')
  const space = ctx.space.id
  const base = `/spaces/${space}/libraries/${lib.id}`
  const edit = can(lib.level, 'edit')
  const full = can(lib.level, 'full')
  const mine = doc.checkedOutBy === ctx.user.id
  const [dialog, setDialog] = useState<'' | 'checkin' | 'move' | 'signoff'>('')
  const act = useAction(async (fn: () => Promise<unknown>, done?: string) => {
    await fn()
    if (done) toast(done)
    onChanged()
  })
  const post = (what: string, body: Record<string, unknown> = {}) => api('POST', `${base}/${what}`, { path: doc.path, ...body })
  const review = (on: boolean) => post('approve', {
    on, expectedFileId: doc.id, expectedEtag: reviewETag(doc),
  })
  const del = () => act.run(async () => {
    if (!(await ask(`Delete ${doc.name}?`, 'Delete'))) return
    await api('DELETE', `${base}/content?${docQuery(doc)}`)
    onGone()
  })
  const tabs: { id: string; label: string; icon: IconName }[] = [{ id: 'details', label: 'Details', icon: 'info' }]
  if (edit) tabs.push({ id: 'versions', label: 'Versions', icon: 'history' })
  if (isArchive(doc.name) && (edit || !lib.contentApproval)) tabs.push({ id: 'contents', label: 'Contents', icon: 'archive' })
  tabs.push({ id: 'approvals', label: 'Approvals', icon: 'approve' })
  return (
    <AppSidebar label="File details" closeLabel="Close details" onClose={onClose}
      figure={<span className={`lib-icon ${kindOf(doc.mime)}`}><Icon name={iconOf(doc.mime)} size={26} /></span>}
      title={doc.name} subtitle={`${size(doc.size)} · ${when.format(new Date(doc.mtime))}`}
      tabs={tabs} tab={tab} onTab={setTab}>
      {tab === 'details' && (
        <div className="stack lib-details">
          {kindOf(doc.mime) === 'image' && <img className="lib-preview" src={previewURL(space, lib.id, doc, 512)} alt="" />}
          {doc.hold && <p className="lib-note"><Icon name="hold" size={16} />On hold</p>}
          {doc.approval === 'pending' && <p className="lib-note"><Icon name="approve" size={16} />Waiting for approval</p>}
          {doc.approval === 'rejected' && <p className="lib-note"><Icon name="approve" size={16} />Rejected</p>}
          {doc.checkedOutBy ? <p className="lib-note">Checked out by {doc.checkedOutName}{doc.checkedOutAt && `, ${when.format(new Date(doc.checkedOutAt))}`}</p> : null}
          {doc.checkinComment && !doc.checkedOutBy && <p className="lib-note">Check-in comment: {doc.checkinComment}</p>}
          {doc.approvalComment && <p className="lib-note">Approval comment: {doc.approvalComment}</p>}
          <div className="lib-actions">
            {onOpen && <Button icon="eye" onClick={onOpen}>Open</Button>}
            {/* Nothing here shows it: Download is what there is to do. */}
            <a className={`btn ${onOpen ? 'btn-secondary' : 'btn-primary'}`} href={docURL(space, lib.id, doc, true)} download><Icon name="download" size={18} /><span>Download</span></a>
            {mayRequest(ctx, lib, doc) && <Button icon="signature" onClick={() => navigate(requestHref(doc.id))}>Request signatures</Button>}
            {edit && !doc.checkedOutBy && <Button icon="checkOut" onClick={() => act.run(() => post('checkout'), 'Checked out')}>Check out</Button>}
            {edit && doc.checkedOutBy && (mine || full) ? <Button icon="checkIn" onClick={() => setDialog('checkin')}>Check in</Button> : null}
            {edit && doc.checkedOutBy && (mine || full) ? <Button icon="discard" onClick={() => act.run(async () => {
              if (!(await ask('Discard the check-out and every change made since?', 'Discard check-out'))) return
              await post('discard')
              toast('Check-out discarded')
            })}>Discard check-out</Button> : null}
            {full && lib.contentApproval && (doc.approval === 'pending' || doc.approval === 'rejected') && (
              <>
                <Button icon="approve" onClick={() => act.run(() => review(true), 'Approved')}>Approve</Button>
                {doc.approval === 'pending' && <Button icon="x" onClick={() => act.run(() => review(false), 'Rejected')}>Reject</Button>}
              </>
            )}
            {full && <Button icon="hold" onClick={() => act.run(() => post('hold', { on: !doc.hold }), doc.hold ? 'Hold released' : 'On hold')}>{doc.hold ? 'Release hold' : 'Hold'}</Button>}
            {edit && <Button icon="move" onClick={() => setDialog('move')}>Rename or move</Button>}
            {edit && <Button icon="trash" kind="danger" onClick={() => void del()}>Delete</Button>}
          </div>
          <ErrorText error={act.error} />
          {columns.length > 0 && (
            <section className="lib-props" aria-label="Properties">
              <h3>Properties</h3>
              {edit ? (
                <Properties space={space} lib={lib.id} doc={doc} columns={columns} names={names} onSaved={onChanged} />
              ) : (
                <dl className="kv">
                  {columns.map((c) => <Fragment key={c.key}><dt>{c.title}</dt><dd><ValueView col={c} value={doc.data[c.key]} names={names} /></dd></Fragment>)}
                </dl>
              )}
            </section>
          )}
        </div>
      )}
      {tab === 'contents' && <ArchiveContents doc={doc} onChanged={onChanged} />}
      {tab === 'versions' && <Versions base={base} doc={doc} onChanged={onChanged} />}
      {tab === 'approvals' && <Approvals space={space} doc={doc} onAsk={() => setDialog('signoff')} edit={edit} />}
      <CheckIn open={dialog === 'checkin'} onClose={() => setDialog('')} onCheckIn={(comment) => act.run(() => post('checkin', { comment }), 'Checked in')} />
      <MoveDialog open={dialog === 'move'} onClose={() => setDialog('')} doc={doc} folder={folder}
        onMove={(to) => act.run(async () => { await api('POST', `${base}/move`, { from: doc.path, to, expectedFileId: doc.id, expectedEtag: reviewETag(doc) }); onGone() }, 'Moved')} />
      {dialog === 'signoff' && <SignOffDialog space={space} lib={lib.id} doc={doc} onClose={() => setDialog('')} onDone={() => { setTab('approvals'); onChanged() }} />}
    </AppSidebar>
  )
}

// Properties is the file's column values, saved together.
function Properties({ space, lib, doc, columns, names, onSaved }: { space: number; lib: number; doc: Doc; columns: Column[]; names: Names; onSaved: () => void }) {
  const save = useAction(async (data: Record<string, unknown>) => {
    if (Object.keys(data).length === 0) return
    await api('PUT', `/spaces/${space}/libraries/${lib}/values`, { path: doc.path, data })
    toast('Saved')
    onSaved()
  })
  return <ValuesForm columns={columns} values={doc.data} names={names} onSubmit={(d) => void save.run(d)} submitLabel="Save properties" busy={save.busy} error={save.error} />
}

function CheckIn({ open, onClose, onCheckIn }: { open: boolean; onClose: () => void; onCheckIn: (comment: string) => void }) {
  const [comment, setComment] = useState('')
  useEffect(() => { if (open) setComment('') }, [open])
  return (
    <Dialog open={open} title="Check in" onClose={onClose}>
      <form className="stack" onSubmit={(e: FormEvent) => { e.preventDefault(); onCheckIn(comment); onClose() }}>
        <div className="field">
          <label htmlFor="checkin-comment">Comment</label>
          <textarea id="checkin-comment" className="space-textarea" rows={3} maxLength={2000} value={comment} onChange={(e) => setComment(e.target.value)} autoFocus />
        </div>
        <div className="actions"><Button kind="primary" type="submit">Check in</Button></div>
      </form>
    </Dialog>
  )
}

// MoveDialog renames a file, or moves it to another folder of the
// library by its path.
function MoveDialog({ open, onClose, doc, folder, onMove }: { open: boolean; onClose: () => void; doc: Doc; folder: string; onMove: (to: string) => void }) {
  const submit = (e: FormEvent<HTMLFormElement>) => {
    e.preventDefault()
    const to = new FormData(e.currentTarget).get('path')
    if (typeof to === 'string' && to !== doc.path) onMove(to.startsWith('/') ? to : joinPath(folder, to))
    onClose()
  }
  return (
    <Dialog open={open} title="Rename or move" onClose={onClose}>
      <form className="stack" onSubmit={submit}>
        <Field key={doc.path} label="New path" name="path" required maxLength={4096} defaultValue={doc.path}
          ref={doc.isDir ? selectFolderName : selectFileName} />
        <div className="actions"><Button kind="primary" type="submit">Move</Button></div>
      </form>
    </Dialog>
  )
}

// ArchiveContents is what is in an archive, and Extract: Files' own section
// (modules/files.ts, contents), given the file as Files has it.
function ArchiveContents({ doc, onChanged }: { doc: Doc; onChanged: () => void }) {
  const registry = useRegistry()
  const { data, error, reload } = useData(() => steady(() => filesApi.byId(doc.id)), [doc.id, doc.etag])
  const Contents = data && registry.modules.flatMap((m) => m.fileActions?.details ?? []).find((d) => d.id === 'contents')?.component
  if (error) return <NotNow error={error} retry={reload} />
  return Contents ? <Suspense fallback={<Loading />}><Contents item={data} onChanged={onChanged} /></Suspense> : <Loading />
}

type FileVersion = { id: number; size: number; mtime: string; author: string; label: string }

// Versions lists a file's kept versions, newest first, each restorable.
function Versions({ base, doc, onChanged }: { base: string; doc: Doc; onChanged: () => void }) {
  const { data, error, reload } = useData(() => api<{ versions: FileVersion[] }>('GET', `${base}/versions?path=${encodeURIComponent(doc.path)}`), [doc.path, doc.mtime])
  const restore = useAction(async (version: number) => {
    await api('POST', `${base}/restore`, { path: doc.path, version })
    toast('Version restored')
    await reload()
    onChanged()
  })
  if (error) return <NotNow error={error} retry={reload} />
  if (!data) return <Loading />
  return (
    <div className="stack">
      <ErrorText error={restore.error} />
      {data.versions.length === 0 ? <p className="muted">No earlier versions</p> : (
        <ul className="lib-rows" aria-label="Versions">
          {data.versions.map((v) => (
            <li key={v.id}>
              <span className="grow"><strong>{when.format(new Date(v.mtime))}</strong><span className="muted"> {size(v.size)}{v.author && ` · ${v.author}`}{v.label && ` · ${v.label}`}</span></span>
              <IconButton icon="restore" label={`Restore version of ${when.format(new Date(v.mtime))}`} onClick={() => void restore.run(v.id)} />
            </li>
          ))}
        </ul>
      )}
    </div>
  )
}

const statusName: Record<string, string> = { pending: 'Waiting', approved: 'Approved', rejected: 'Rejected', cancelled: 'Withdrawn' }

// Approvals lists the file's approvals and sign-offs, and asks for one.
function Approvals({ space, doc, onAsk, edit }: { space: number; doc: Doc; onAsk: () => void; edit: boolean }) {
  const { data, error, reload } = useData(() => api<{ approvals: Approval[] }>('GET', `/spaces/${space}/approvals?target=file&object=${doc.id}`), [space, doc])
  return (
    <div className="stack">
      {edit && <div><Button icon="send" onClick={onAsk}>Request sign-off</Button></div>}
      {error ? <NotNow error={error} retry={reload} /> : !data ? <Loading /> : data.approvals.length === 0 ? <p className="muted">No approvals</p> : (
        <ul className="lib-rows" aria-label="Approvals">
          {data.approvals.map((a) => (
            <li key={a.id}>
              <span className="grow lib-approval">
                <span><strong>{a.purpose === 'signoff' ? 'Sign-off' : 'Approval'}</strong> <Badge tone={a.status === 'approved' ? 'ok' : a.status === 'pending' ? 'warn' : 'neutral'}>{statusName[a.status]}</Badge></span>
                <span className="muted">{a.requester} · {when.format(new Date(a.createdAt))}</span>
                {a.responses.map((r, i) => <span key={i} className="muted">{r.name}: {r.decision}{r.comment && ` (${r.comment})`}</span>)}
              </span>
            </li>
          ))}
        </ul>
      )}
    </div>
  )
}

type Person = { id: number; username: string; displayName: string }

// SignOffDialog asks chosen people to sign the file off: any one or all of
// them, by an optional date.
function SignOffDialog({ space, lib, doc, onClose, onDone }: { space: number; lib: number; doc: Doc; onClose: () => void; onDone: () => void }) {
  const [q, setQ] = useState('')
  const [found, setFound] = useState<Person[]>([])
  const [picked, setPicked] = useState<Person[]>([])
  const [mode, setMode] = useState<'any' | 'all'>('any')
  const [due, setDue] = useState('')
  const [message, setMessage] = useState('')
  useEffect(() => {
    if (!q.trim()) {
      setFound([])
      return
    }
    let old = false
    const t = setTimeout(() => api<{ people: Person[] }>('GET', `/people?q=${encodeURIComponent(q)}`).then((r) => old || setFound(r.people ?? []), () => old || setFound([])), 200)
    return () => {
      old = true
      clearTimeout(t)
    }
  }, [q])
  const send = useAction(async () => {
    await api('POST', `/spaces/${space}/signoffs`, { target: 'file', path: doc.path, containerId: lib, approvers: picked.map((p) => p.id), mode,
      expectedFileId: doc.id, expectedEtag: reviewETag(doc),
      dueAt: due ? new Date(due).toISOString() : undefined, message })
    toast('Sign-off requested')
    onDone()
    onClose()
  })
  return (
    <Dialog open title="Request sign-off" onClose={onClose}>
      <form className="stack" onSubmit={(e: FormEvent) => { e.preventDefault(); void send.run() }}>
        <div className="field">
          <label htmlFor="signoff-q">Approvers</label>
          {picked.length > 0 && (
            <div className="chips">
              {picked.map((p) => <span key={p.id} className="chip">{p.displayName || p.username}<IconButton icon="x" type="button" label={`Remove ${p.displayName || p.username}`} onClick={() => setPicked((x) => x.filter((y) => y.id !== p.id))} /></span>)}
            </div>
          )}
          <input id="signoff-q" value={q} onChange={(e) => setQ(e.target.value)} placeholder="Name or username" autoComplete="off" autoFocus />
        </div>
        {found.length > 0 && (
          <ul className="space-picks" aria-label="People found">
            {found.map((p) => <li key={p.id}><button type="button" onClick={() => { setPicked((x) => x.some((y) => y.id === p.id) ? x : [...x, p]); setQ('') }}>{p.displayName || p.username} <span className="muted">{p.username}</span></button></li>)}
          </ul>
        )}
        <fieldset className="choice">
          <legend>Who decides</legend>
          <label><input type="radio" name="mode" checked={mode === 'any'} onChange={() => setMode('any')} />Any one</label>
          <label><input type="radio" name="mode" checked={mode === 'all'} onChange={() => setMode('all')} />Everyone</label>
        </fieldset>
        <Field label="Due" type="datetime-local" value={due} onChange={(e) => setDue(e.target.value)} />
        <div className="field">
          <label htmlFor="signoff-msg">Message</label>
          <textarea id="signoff-msg" className="space-textarea" rows={2} maxLength={2000} value={message} onChange={(e) => setMessage(e.target.value)} />
        </div>
        <ErrorText error={send.error} />
        <div className="actions"><Button kind="primary" type="submit" disabled={picked.length === 0} busy={send.busy}>Send</Button></div>
      </form>
    </Dialog>
  )
}
