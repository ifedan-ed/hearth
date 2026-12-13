// Choosing from Hearth Files without leaving mail: files to attach (or to
// send as links), or a folder to save an attachment into. A small
// browser over the Files API (Files' own picker, files/pick.tsx): folders
// open on click, files tick on and off; the path above goes back up.
import { Button } from '../../ui/ui'
import { type Item } from '../files/fapi'
import { PickFiles } from '../files/pick'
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

/** Pick a folder of Files to save an attachment, or all of a message's, into (Files' own folder picker, with its New folder). */
export { PickFolder as FolderPicker } from '../files/PickFolder'
