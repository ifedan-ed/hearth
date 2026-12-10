// Contents: the PDF's outline as a tree one can fold and filter
// (ui/outline, the same as the reader's Contents), the entry for the page
// in view marked; a press goes there. A PDF one may change has Edit
// contents in the head: the list with each entry's actions
// (contentsEdit.tsx), and back to the tree with Done.
import { lazy, Suspense, useCallback, useEffect, useState } from 'react'
import { ErrorText, IconButton, Loading } from '../../ui/ui'
import { pagesOf, type PdfOutlineEntry } from '../../ui/outline/pdf'
import { pdfApi, type Bookmark, type PDFOp } from './api'
import { AddEntry, addOp, EntryList } from './contentsEdit'
import { PanelHead, reasonFor, Refused, type PanelProps } from './Workspace'

// (Typed as the module's own component: lazy() drops its type parameter.)
const OutlineTree = lazy(() => import('../../ui/outline/OutlineTree')) as unknown as typeof import('../../ui/outline/OutlineTree').default

type Props = PanelProps & { outline: PdfOutlineEntry[] }

export default function ContentsPanel({ info, doc, surface, page, edit, onClose, phone, outline }: Props) {
  const noPages = reasonFor(info.restricted, 'pages')
  const mayChange = info.canEdit && info.editable
  const canMark = mayChange && !noPages
  const [editing, setEditing] = useState(false)
  const placesOf = useCallback((items: readonly PdfOutlineEntry[], signal: AbortSignal) => pagesOf(doc, items.map((e) => e.dest), signal), [doc])
  const pick = useCallback((e: PdfOutlineEntry) => {
    void (surface.viewer.linkService as unknown as { goToDestination: (d: unknown) => Promise<void> }).goToDestination(e.dest)
    // On a phone the sheet covers the page it went to.
    if (phone) onClose()
  }, [surface, phone, onClose])
  return (
    <div className={`pdf-panel-body${editing ? '' : ' pdf-contents'}`}>
      <PanelHead title="Contents" onClose={onClose} note={editing} actions={mayChange && (
        <IconButton icon={editing ? 'check' : 'pencil'} label={editing ? 'Done' : 'Edit contents'} aria-pressed={editing} onClick={() => setEditing(!editing)} />
      )} />
      {editing
        ? <Editing info={info} page={page} canMark={canMark} noPages={noPages} edit={edit} go={(p) => { if (p) surface.viewer.currentPageNumber = p }} />
        : (
          <Suspense fallback={<Loading />}>
            <OutlineTree items={outline} label="Contents" placesOf={placesOf} at={page} showPlace onPick={pick} />
          </Suspense>
        )}
    </div>
  )
}

// Editing is the outline as the server reads it, with an entry added at
// the page in view and each entry's actions.
function Editing({ info, page, canMark, noPages, edit, go }: Pick<PanelProps, 'info' | 'page' | 'edit'> & { canMark: boolean; noPages: string; go: (p: number | null) => void }) {
  const [marks, setMarks] = useState<{ list: Bookmark[]; more: boolean } | null>(null)
  const [error, setError] = useState<unknown>(null)
  const [busy, setBusy] = useState('')
  useEffect(() => {
    let gone = false
    pdfApi.properties(info.id).then((p) => { if (!gone) setMarks({ list: p.bookmarks as unknown as Bookmark[], more: !!p.moreBookmarks }) }, (e) => !gone && setError(e))
    return () => { gone = true }
  }, [info.id, info.etag])
  const send = async (what: string, ops: PDFOp[]) => {
    setBusy(what)
    setError(null)
    try { return await edit(ops) } finally { setBusy('') }
  }
  return (
    <section aria-label="Edit contents">
      <Refused reason={noPages} />
      {canMark && <AddEntry page={page} busy={busy === 'add'} onAdd={(title) => send('add', [addOp(title, page)])} />}
      {!marks ? (error ? null : <Loading />) : canMark && <EntryList marks={marks.list} page={page} go={go} send={send} />}
      {marks?.more && <p className="muted">The first 1,000 entries are shown</p>}
      <ErrorText error={error} />
    </section>
  )
}
