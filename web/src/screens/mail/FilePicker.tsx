// Choosing from Hearth Files without leaving mail: files to attach (or to
// send as links), or a folder to save an attachment into. A small
// browser over the Files API (Files' own picker, files/pick.tsx): folders
// open on click, files tick on and off; the path above goes back up.
import { useState, type ReactNode } from 'react'
import { Icon } from '../../ui/icons'
import { Button, Dialog, ErrorText, Loading } from '../../ui/ui'
import { type Item } from '../files/fapi'
import { Crumbs, PickFiles, useFolder } from '../files/pick'
import { fileSize } from './core/format'

/** Pick files: their paths, sizes and types go back on "Attach" or "Send as links". */
export function FilePicker({ onClose, onPick }: { onClose: () => void, onPick: (files: Item[], mode: 'attach' | 'link') => void }) {
  return (
    <PickFiles title="Attach from Files" action="Attach" multiple accept={() => true} onClose={onClose} onPick={(l) => onPick(l, 'attach')}
      detail={(it) => <span className="muted">{fileSize(it.size)}</span>}
      buttons={(picked) => <>
        <Button icon="link" disabled={picked.length === 0} onClick={() => onPick(picked, 'link')}>Send as links</Button>
        <Button kind="primary" icon="paperclip" disabled={picked.length === 0} onClick={() => onPick(picked, 'attach')}>Attach{picked.length > 1 ? ` ${picked.length}` : ''}</Button>
      </>} />
  )
}

/**
 * Pick a folder of Files (to save an attachment, or all of a message's,
 * into). `extra` is shown above the buttons: Save all's "Always save
 * from this sender here".
 */
export function FolderPicker({ title, action, onClose, onPick, extra }: { title: string, action: string, onClose: () => void, onPick: (folder: string) => void, extra?: ReactNode }) {
  const [path, setPath] = useState('/')
  const { items, error } = useFolder(path)
  const folders = items?.filter((it) => it.isDir) ?? null
  return (
    <Dialog open title={title} onClose={onClose}>
      <Crumbs path={path} go={setPath} className="mail-pick-crumbs" />
      <ErrorText error={error} />
      <ul className="mail-pick" aria-label="Folders">
        {folders === null ? <li><Loading /></li> : folders.length === 0 ? <li className="muted mail-pick-empty">No folders inside</li> : folders.map((it) => (
          <li key={it.path}><button type="button" className="mail-pick-row" onClick={() => setPath(it.path)}><Icon name="folder" size={20} /><span className="mail-pick-name">{it.name}</span><Icon name="chevron" size={16} /></button></li>
        ))}
      </ul>
      {extra}
      <div className="actions">
        <Button kind="ghost" onClick={onClose}>Cancel</Button>
        <Button kind="primary" onClick={() => onPick(path)}>{action}</Button>
      </div>
    </Dialog>
  )
}
