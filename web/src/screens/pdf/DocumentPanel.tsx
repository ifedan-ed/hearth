// Document: what the PDF says about itself and carries. Its properties
// (title, author, subject, keywords; the program that made it) and its
// attachments (added from Files, saved as files next to it, deleted).
// Its contents (the outline) are the Contents panel's (ContentsPanel.tsx);
// a PDF with none yet gets its first entry here, after which Contents
// shows in the toolbar. Every change is an Edit the toolbar's Undo takes
// back (internal/pdfops more.go).
import { Fragment, useEffect, useRef, useState } from 'react'
import { Button, ErrorText, IconButton, Loading, toast } from '../../ui/ui'
import { PickFiles } from '../files/pick'
import { folderOf, pdfApi, size, type PDFOp, type Properties } from './api'
import { AddEntry, addOp } from './contentsEdit'
import { PanelHead, reasonFor, Refused, type PanelProps } from './Workspace'

const fields: [keyof Properties & string, string][] = [['title', 'Title'], ['author', 'Author'], ['subject', 'Subject'], ['keywords', 'Keywords']]
// The information dictionary's own names for them.
const keys: Record<string, string> = { title: 'Title', author: 'Author', subject: 'Subject', keywords: 'Keywords' }

export default function DocumentPanel({ info, page, edit, onClose }: PanelProps) {
  const [props, setProps] = useState<Properties | null>(null)
  const [form, setForm] = useState<Record<string, string>>({})
  // had: the properties as last read. What was typed over them and not
  // saved stays when another change brings a new version.
  const had = useRef<Properties | null>(null)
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
      const before = had.current
      had.current = p
      setForm((f) => Object.fromEntries(fields.map(([k]) => {
        const now = String(p[k] ?? '')
        return [k, before && f[k] !== String(before[k] ?? '') && f[k].trim() !== now ? f[k] : now]
      })))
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
  const noMarks = !(props.bookmarks as unknown[] | null)?.length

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
      {noMarks && canMark && (
        <section aria-label="Contents">
          <h3>Contents</h3>
          <AddEntry page={page} busy={busy === 'add'} onAdd={(title) => send('add', [addOp(title, page)])} />
        </section>
      )}
      <section aria-label="Attachments">
        <h3>Attachments</h3>
        {props.attachments.length === 0 ? <p className="muted">No attachments</p> : (
          <ul className="pdf-list">
            {props.attachments.map((a) => (
              <li key={a.index}>
                <span title={a.description}>{a.name}<small className="muted"> · {size(a.size)}</small></span>
                <span className="pdf-row">
                  {info.canCreate && <IconButton icon="download" label={`Save ${a.name} to Files`} disabled={busy !== ''} onClick={async () => {
                    setBusy('save')
                    try { toast(`Saved ${(await pdfApi.saveAttachments(info.id, [a.index])).files.map((f) => f.name).join(', ')}`) } catch (e) { setError(e) } finally { setBusy('') }
                  }} />}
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
