// The composer's + menu: what can be put into a chat besides words. Its
// own chunk, fetched when the + button is first pointed at or pressed.
import { RowMenu, type MenuAction } from '../../ui/rowmenu'
import { aboveButton } from './menuat'
import type { Room } from './store'

// PlusMenu opens above the + button.
export function PlusMenu({ anchor, room, onClose, onThread }: { anchor: DOMRect; room: Room; onClose: () => void; onThread: () => void }) {
  const actions: MenuAction[] = [
    { label: 'Create a thread', icon: 'comment', hidden: room.kind === 'file', run: onThread },
  ]
  return <RowMenu at={aboveButton(anchor, actions)} actions={actions} close={onClose} />
}
