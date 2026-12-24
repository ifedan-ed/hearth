// The menu of a chat in the list: a right click, a press and hold on a
// touch screen, the menu key or Shift+F10, or the row's … button. Its own
// chunk, fetched when a menu is first opened. What it offers goes by the
// chat's kind; the same actions are in Chat details.
import { useRef, type MouseEvent } from 'react'
import { api } from '../../api/client'
import { navigate } from '../../lib/router'
import { RowMenu, type MenuAction } from '../../ui/rowmenu'
import { toast } from '../../ui/ui'
import { deleteChat, deleteForEveryone, leaveChat } from './deletechat'
import { hide, setFavourite, setMuted } from './panels'
import { refresh, type Room } from './store'

// saved runs a small change and says when it was refused.
const saved = (work: () => Promise<unknown>) => void work().then(refresh).catch((e: Error) => toast(e.message || 'Not saved'))

export default function ListMenu({ room, at, me, open, close }: { room: Room; at: { x: number; y: number }; me: number; open: boolean; close: () => void }) {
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
  // The menu of a press and hold comes up under the finger. What lifting it
  // brings to the page behind the menu (a click, Android's own long press)
  // is no press outside: only one that began there closes it.
  const pressed = useRef(false)
  const guard = (e: MouseEvent) => {
    if (pressed.current || (e.target as Element).className !== 'menu-scrim') return
    e.preventDefault()
    e.stopPropagation()
  }
  return (
    <div onPointerDownCapture={() => (pressed.current = true)} onClickCapture={guard} onContextMenuCapture={guard}>
      <RowMenu at={at} actions={actions} close={close} />
    </div>
  )
}
