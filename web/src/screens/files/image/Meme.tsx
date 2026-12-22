// "Make a meme" on a picture in Files: the picture editor, opened on its
// Text tool. Its Save asks as always, with the copy highlighted.
import type { SelectionDialogProps } from '../../../shell/modules'
import { can, P } from '../fapi'
import Editor from './Editor'

export function Meme({ items: [item], onDone, onClose }: SelectionDialogProps) {
  return <Editor item={item} first="text" writable={can(item, P.update)} onClose={onClose} onSaved={() => { onDone(); onClose() }} />
}
