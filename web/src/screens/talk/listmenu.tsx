// The menu of a chat in the list: a right click, a press and hold on a
// touch screen, the menu key or Shift+F10, or the row's … button. Its own
// chunk, fetched when a menu is first opened. What it offers goes by the
// chat's kind; the same actions are in Chat details.
import { api } from '../../api/client'
import { navigate } from '../../lib/router'
import { HeldMenu } from '../../ui/heldmenu'
import type { MenuAction } from '../../ui/rowmenu'
import { toast } from '../../ui/ui'
import { deleteChat, deleteForEveryone, leaveChat } from './deletechat'
import { hide, setFavourite, setMuted } from './panels'
import { refresh } from './store'
import type { RowMenuAt } from './Talk'

// saved runs a small change and says when it was refused.
const saved = (work: () => Promise<unknown>) => void work().then(refresh).catch((e: Error) => toast(e.message || 'Not saved'))

// at: where it was asked for; without one (the keyboard, the … button) the
// end of the row, from.
export default function ListMenu({ room, at, from, me, open, close }: RowMenuAt & { me: number; open: boolean; close: () => void }) {
  const row = from.getBoundingClientRect()
  const id = room.id
  const self = room.kind === 'self'
  const unread = room.unread > 0 || !!room.unreadMark
  const actions: MenuAction[] = [
    { label: 'Open', icon: 'chat', run: () => navigate(`/talk/r/${id}`) },
    { label: 'Mark as read', icon: 'checkAll', hidden: !unread, run: () => saved(() => api('PUT', `/talk/rooms/${id}/read`, { seq: room.lastSeq })) },
    // The open chat would be read again at once: it closes.
    { label: 'Mark as unread', icon: 'mail', hidden: unread || self, run: () => {
      if (open) navigate('/talk')
      saved(() => api('PUT', `/talk/rooms/${id}/unread`))
    } },
    { label: room.favourite ? 'Remove from favourites' : 'Add to favourites', icon: 'star', run: () => void setFavourite(id, !room.favourite) },
    { label: room.muted ? 'Unmute' : 'Mute', icon: room.muted ? 'bell' : 'bellOff', hidden: self, run: () => void setMuted(id, !room.muted) },
    { label: 'Chat details', icon: 'info', run: () => navigate(`/talk/r/${id}?details=1`) },
    'sep',
    { label: 'Hide chat', icon: 'eyeOff', hidden: room.kind !== 'direct' && !self, run: () => void hide(id, open) },
    { label: 'Leave', icon: 'logout', hidden: room.kind !== 'group', run: () => void leaveChat(room, me, open) },
    { label: 'Delete chat', icon: 'trash', danger: true, run: () => void deleteChat(room, open) },
    { label: 'Delete for everyone', icon: 'trash', danger: true, hidden: room.kind !== 'group' || room.role !== 'owner', run: () => void deleteForEveryone(room, open) },
  ]
  return <HeldMenu at={at ?? { x: row.right - 48, y: row.bottom - 16 }} actions={actions} close={close} />
}
