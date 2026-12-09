// Document: what the PDF says about itself and carries. Its properties
// (title, author, subject, keywords; the program that made it), its
// bookmarks (the outline: added at the page in view, renamed, moved up,
// down, in and out, pointed at another page, deleted) and its attachments
// (added from Files, saved as files next to it, deleted). Every change is
// an Edit the toolbar's Undo takes back (internal/pdfops more.go).
import { Fragment, useEffect, useState } from 'react'
import { Button, ErrorText, IconButton, Loading, toast } from '../../ui/ui'
import { PickFiles } from '../files/pick'
import { folderOf, pdfApi, size, type Bookmark, type PDFOp, type Properties } from './api'
import { PanelHead, reasonFor, Refused, type PanelProps } from './Workspace'

const fields: [keyof Properties & string, string][] = [['title', 'Title'], ['author', 'Author'], ['subject', 'Subject'], ['keywords', 'Keywords']]
// The information dictionary's own names for them.
const keys: Record<string, string> = { title: 'Title', author: 'Author', subject: 'Subject', keywords: 'Keywords' }

export default function DocumentPanel({ info, surface, page, edit, onClose }: PanelProps) {
  const [props, setProps] = useState<Properties | null>(null)
  const [form, setForm] = useState<Record<string, string>>({})
  const [error, setError] = useState<unknown>(null)
  const [busy, setBusy] = useState('')
  const [attaching, setAttaching] = useState(false)
  // Properties and attachments are the document's content, bookmarks its
  // pages' (the PDF's own security settings allow each on its own):
  // what they refuse is shown, with the reason in place of its controls.
  const noContent = reasonFor(info.restricted, 'content'), noPages = reasonFor(info.restricted, 'pages')
  const mayChange = info.canEdit && info.editable
  const canChange = mayChange && !noContent
  const canMark = mayChange && !noPages
  useEffect(() => {
    let gone = false
    pdfApi.properties(info.id).then((p) => {
      if (gone) return
      setProps(p)
      setForm(Object.fromEntries(fields.map(([k]) => [k, String(p[k] ?? '')])))
    }, (e) => !gone && setError(e))
    return () => { gone = true }
  }, [info.id, info.etag])
  if (!props) {
    return (
      <div className="pdf-panel-body">
        <PanelHead title="Document" onClose={onClose} />
        {error ? <ErrorText error={error} /> : <Loading />}
      </div>
    )
  }
  const send = async (what: string, ops: PDFOp[]) => {
    setBusy(what)
    setError(null)
    try { return await edit(ops) } finally { setBusy('') }
  }
  const changed = fields.filter(([k]) => (form[k] ?? '') !== String(props[k] ?? ''))
  const marks = props.bookmarks as unknown as Bookmark[]
  const go = (p: number | null) => { if (p) surface.viewer.currentPageNumber = p }

  return (
    <div className="pdf-panel-body">
      <PanelHead title="Document" onClose={onClose} />
      <section aria-label="Properties">
        <h3>Properties</h3>
        {mayChange && <Refused reason={noContent} />}
        <form className="stack pdf-wide" onSubmit={(e) => {
          e.preventDefault()
          void send('props', changed.map(([k]) => ({ op: 'set_info', name: keys[k], text: form[k].trim() })))
        }}>
          {fields.map(([k, label]) => (
            <label key={k} className="pdf-label">{label}
              <input className="pdf-input" value={form[k] ?? ''} readOnly={!canChange} maxLength={2000} onChange={(e) => setForm({ ...form, [k]: e.target.value })} />
            </label>
          ))}
          {canChange && <div className="actions start"><Button kind="primary" type="submit" disabled={!changed.length} busy={busy === 'props'}>Save</Button></div>}
        </form>
        <dl className="pdf-facts">
          {props.creator && <><dt>Made with</dt><dd>{props.creator}</dd></>}
          {props.producer && <><dt>PDF by</dt><dd>{props.producer}</dd></>}
          {props.version && <><dt>PDF version</dt><dd>{props.version}</dd></>}
          {props.custom.map((c) => <Fragment key={c.name}><dt>{c.name}</dt><dd>{c.value}</dd></Fragment>)}
        </dl>
      </section>
      <section aria-label="Bookmarks">
        <h3>Bookmarks</h3>
        {mayChange && <Refused reason={noPages} />}
        {canMark && <AddBookmark page={page} busy={busy === 'add'} onAdd={(title) => send('add', [{ op: 'bookmark', action: 'add', text: title, page }])} />}
        {marks.length === 0 ? <p className="muted">No bookmarks</p> : (
          <ul className="pdf-outline" role="tree" aria-label="Bookmarks">
            {marks.map((b, i) => <BookmarkRow key={b.path.join('.')} b={b} siblings={marks.length} index={i} page={page} canChange={canMark} go={go} send={send} />)}
          </ul>
        )}
        {props.moreBookmarks && <p className="muted">The first 1,000 bookmarks are shown</p>}
      </section>
      <section aria-label="Attachments">
        <h3>Attachments</h3>
        {props.attachments.length === 0 ? <p className="muted">No attachments</p> : (
          <ul className="pdf-list">
            {props.attachments.map((a) => (
              <li key={a.index}>
                <span title={a.description}>{a.name}<small className="muted"> · {size(a.size)}</small></span>
                <span className="pdf-row">
                  <IconButton icon="download" label={`Save ${a.name} to Files`} disabled={!info.canCreate || busy !== ''} onClick={async () => {
                    setBusy('save')
                    try { toast(`Saved ${(await pdfApi.saveAttachments(info.id, [a.index])).files.map((f) => f.name).join(', ')}`) } catch (e) { setError(e) } finally { setBusy('') }
                  }} />
                  {canChange && !a.comment && <IconButton icon="trash" label={`Delete ${a.name}`} disabled={busy !== ''} onClick={() => void send('detach', [{ op: 'detach', name: a.name }])} />}
                </span>
              </li>
            ))}
          </ul>
        )}
        {canChange && <Button icon="paperclip" busy={busy === 'attach'} onClick={() => setAttaching(true)}>Attach a file…</Button>}
      </section>
      <ErrorText error={error} />
      {attaching && <PickFiles title="Attach" action="Attach" accept={(it) => !it.isDir} start={folderOf(info.path)} onClose={() => setAttaching(false)}
        onPick={([it]) => { setAttaching(false); void send('attach', [{ op: 'attach', file: it.id, name: it.name }]) }} />}
    </div>
  )
}

function AddBookmark({ page, busy, onAdd }: { page: number; busy: boolean; onAdd: (title: string) => Promise<boolean> }) {
  const [title, setTitle] = useState('')
  return (
    <form className="pdf-row" onSubmit={async (e) => { e.preventDefault(); if (title.trim() && (await onAdd(title.trim()))) setTitle('') }}>
      <input className="pdf-input" aria-label={`New bookmark at page ${page}`} placeholder={`Bookmark page ${page}`} value={title} maxLength={500} onChange={(e) => setTitle(e.target.value)} />
      <Button type="submit" icon="plus" disabled={!title.trim()} busy={busy}>Add</Button>
    </form>
  )
}

// BookmarkRow is one bookmark with its children; its actions (rename,
// move, page, delete) open from its own button, so the list stays a list.
function BookmarkRow({ b, index, siblings, page, canChange, go, send }: {
  b: Bookmark; index: number; siblings: number; page: number; canChange: boolean
  go: (p: number | null) => void; send: (what: string, ops: PDFOp[]) => Promise<boolean>
}) {
  const [acting, setActing] = useState(false)
  const [title, setTitle] = useState(b.title)
  const pos = b.path[b.path.length - 1]
  const parent = b.path.slice(0, -1)
  const act = async (ops: PDFOp[]) => { if (await send('mark', ops)) setActing(false) }
  const move = (to: number[], position?: number) => act([{ op: 'bookmark', action: 'move', path: b.path, parent: to, at: position }])
  return (
    <li role="treeitem" aria-expanded={b.children.length ? true : undefined} aria-selected={false}>
      <div className="pdf-outline-row">
        <button type="button" className="pdf-outline-title" onClick={() => go(b.page)}>
          <span>{b.title || 'Untitled'}</span>{b.page && <small className="muted">{b.page}</small>}
        </button>
        {canChange && <IconButton icon="more" label={`Change ${b.title}`} aria-expanded={acting} onClick={() => setActing(!acting)} />}
      </div>
      {acting && (
        <div className="pdf-outline-acts stack">
          <form className="pdf-row" onSubmit={(e) => { e.preventDefault(); if (title.trim()) void act([{ op: 'bookmark', action: 'rename', path: b.path, text: title.trim() }]) }}>
            <input className="pdf-input" aria-label="Title" value={title} maxLength={500} onChange={(e) => setTitle(e.target.value)} />
            <Button type="submit" disabled={!title.trim() || title === b.title}>Rename</Button>
          </form>
          <div className="pdf-row wrap">
            <IconButton icon="arrowUp" label="Move up" disabled={index === 0} onClick={() => void move(parent, pos - 1)} />
            <IconButton icon="arrowDown" label="Move down" disabled={index === siblings - 1} onClick={() => void move(parent, pos + 1)} />
            <IconButton icon="indent" label="Under the one above" disabled={index === 0} onClick={() => void move([...parent, pos - 1])} />
            <IconButton icon="outdent" label="Out one level" disabled={parent.length === 0} onClick={() => void move(parent.slice(0, -1), parent[parent.length - 1] + 1)} />
            <Button onClick={() => void act([{ op: 'bookmark', action: 'page', path: b.path, page }])} disabled={b.page === page}>To page {page}</Button>
            <IconButton icon="trash" label="Delete" onClick={() => void act([{ op: 'bookmark', action: 'delete', path: b.path }])} />
          </div>
        </div>
      )}
      {b.children.length > 0 && (
        <ul role="group">
          {b.children.map((c, i) => <BookmarkRow key={c.path.join('.')} b={c} index={i} siblings={b.children.length} page={page} canChange={canChange} go={go} send={send} />)}
        </ul>
      )}
    </li>
  )
}
