// From a link: an address and a folder, then the download's progress
// while the dialog stays open. The download is the server's from the
// moment it is started (a job, internal/linkupload): while it runs the
// dialog's Close reads "Continue in background" and leaves it running
// (Files' transfers panel and the bell's notification follow it), and
// Stop download asks first, then cancels the job (what it received is
// removed). One dialog for Files' New menu and Home's Upload menu, loaded
// when chosen.
import { lazy, Suspense, useState, type FormEvent } from 'react'
import { Link } from '../../lib/router'
import { ask, Button, Dialog, ErrorText, Field, useAction } from '../../ui/ui'
import { linkActive, linkName, startLink, useLinkUpload } from './links'
import { Bar, stateWords, StopQuestion } from './linkrow'
import { folderWords } from './paths'
import type { NewFileDialogProps } from '../../shell/modules'
import './link.css'

const PickFolder = lazy(() => import('./PickFolder').then((m) => ({ default: m.PickFolder })))

export function LinkDialog({ folder: start, onClose }: { folder: string; onClose: () => void }) {
  const [url, setUrl] = useState('')
  const [folder, setFolder] = useState(start)
  const [choosing, setChoosing] = useState(false)
  const [id, setId] = useState<number | null>(null)
  const up = useLinkUpload(id)
  const go = useAction(async (e: FormEvent) => {
    e.preventDefault()
    setId((await startLink(url.trim(), folder)).id)
  })
  // Stop download asks first (StopQuestion), then cancels the job.
  const [asking, setAsking] = useState(false)
  // An address typed and not sent is asked about before it is lost.
  const guard = () => (id !== null || url.trim() === '' ? true : ask('Discard the link?', 'Discard'))
  return (
    <Dialog open title="From a link" onClose={onClose} guard={guard}>
      {up === null ? (
        <form className="stack" onSubmit={(e) => void go.run(e)}>
          <Field label="Link" type="url" inputMode="url" autoComplete="off" spellCheck={false} required autoFocus placeholder="https://"
            value={url} onChange={(e) => setUrl(e.target.value)} />
          <div className="field-row lk-folder">
            <span className="lk-label">Save to</span>
            <span className="lk-where" title={folder}>{folderWords(folder)}</span>
            <Button type="button" onClick={() => setChoosing(true)}>Change</Button>
          </div>
          <ErrorText error={go.error} />
          <div className="actions">
            <Button type="button" kind="ghost" onClick={onClose}>Cancel</Button>
            <Button type="submit" kind="primary" busy={go.busy} disabled={url.trim() === ''}>Download</Button>
          </div>
        </form>
      ) : (
        <div className="stack">
          <div className={`lk-progress ${up.state}`} role="status" aria-label={linkName(up)}>
            <span className="lk-name">{linkName(up)}</span>
            <span className="lk-state">{stateWords(up)}</span>
            <Bar u={up} />
          </div>
          <div className="actions">
            {up.state === 'done' && up.fileId ? <Link className="btn btn-secondary" href={`/files/id/${up.fileId}`} onClick={onClose}><span>Show</span></Link> : null}
            {linkActive(up) && <Button kind="ghost" disabled={up.state === 'cancelling'} onClick={() => setAsking(true)}>Stop download</Button>}
            <Button kind="primary" onClick={onClose}>{linkActive(up) ? 'Continue in background' : 'Close'}</Button>
          </div>
        </div>
      )}
      <StopQuestion u={asking && up && linkActive(up) ? up : null} onClose={() => setAsking(false)} />
      {choosing && (
        <Suspense fallback={null}>
          <PickFolder title="Save to" action="Choose" start={folder} onClose={() => setChoosing(false)} onPick={(f) => { setFolder(f); setChoosing(false) }} />
        </Suspense>
      )}
    </Dialog>
  )
}

/** Files' New menu entry: the dialog for the folder on screen. */
export function LinkFromFiles({ folder, onClose }: NewFileDialogProps) {
  return <LinkDialog folder={folder} onClose={onClose} />
}
