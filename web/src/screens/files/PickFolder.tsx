// Choosing a folder of Files inside another tool, in a file of its own
// so that the file pickers (pick.tsx's PickFiles, which References and
// Mail's attach load) do not carry New folder with them.
import { useState, type ReactNode } from 'react'
import { Icon } from '../../ui/icons'
import { Button, Dialog, ErrorText, Loading } from '../../ui/ui'
import { NotNow } from '../../ui/waiting'
import { NewFolder } from './NewFolder'
import { Crumbs, useFolder } from './pick'
import './pick.css'

/**
 * Pick a folder: Mail's Save to Files and Save all, uploads' destination,
 * link uploads, the PDF tools. New folder (NewFolder.tsx) makes one in the
 * folder shown, where one may add, and opens it, so it is the one picked.
 * `extra` is shown above the buttons (Save all's "Always save from this
 * sender here"). `failed` is why the folder picked could not be used; one
 * reason shows at a time, the folder's own first.
 */
export function PickFolder({ title, action, start = '/', onClose, onPick, extra, failed }: { title: string; action: string; start?: string; onClose: () => void; onPick: (folder: string) => void; extra?: ReactNode; failed?: unknown }) {
  const [path, setPath] = useState(start)
  const [naming, setNaming] = useState(false)
  const { items, writable, error, again } = useFolder(path)
  const folders = items?.filter((it) => it.isDir) ?? null
  return (
    <Dialog open title={title} onClose={onClose}>
      <Crumbs path={path} go={setPath} className="pick-crumbs" />
      <ErrorText error={error ? null : failed} />
      <ul className="pick pick-folders" aria-label="Folders">
        {folders === null ? <li className="pick-line">{error ? <NotNow error={error} retry={again} /> : <Loading />}</li> : folders.length === 0 ? <li className="muted pick-line">No folders inside</li> : folders.map((it) => (
          <li key={it.path}><button type="button" className="pick-row" onClick={() => setPath(it.path)}><Icon name="folder" size={20} /><span className="pick-name">{it.name}</span><Icon name="chevron" size={16} /></button></li>
        ))}
      </ul>
      {extra}
      <div className="actions">
        {writable && folders && <NewFolder key={path} dir={path} taken={folders.map((f) => f.name)} onMade={setPath} onNaming={setNaming} />}
        <Button kind="ghost" onClick={onClose}>Cancel</Button>
        <Button kind="primary" disabled={naming} onClick={() => onPick(path)}>{action}</Button>
      </div>
    </Dialog>
  )
}
