// Leaving a chat and deleting one (docs/decisions.md, "Deleting a chat"),
// each after one question, from the chat list's menu and Chat details:
// deleting for oneself takes the chat and its history off all the person's
// devices and leaves the others theirs; a group's owner can also delete
// it for everyone. away: it is the chat on screen, which closes.
import { api } from '../../api/client'
import { navigate } from '../../lib/router'
import { ask, toast } from '../../ui/ui'
import { leave } from './members'
import { roomName } from './Talk'
import { refresh, type Room } from './store'

async function done(work: () => Promise<unknown>, away: boolean, failed: string) {
  try {
    await work()
  } catch (e) {
    toast(e instanceof Error ? e.message : failed)
    return
  }
  if (away) navigate('/talk')
}

export async function leaveChat(room: Room, me: number, away: boolean) {
  if (await ask(`Leave ${roomName(room)}?`, 'Leave')) await done(() => leave(room.id, me), away, 'Not left')
}

// consequence is what deleting a chat for oneself does, by its kind.
function consequence(room: Room): string {
  const later = room.scheduled > 0 ? ' Your scheduled messages in it are not sent.' : ''
  if (room.kind === 'self') return `Delete all your notes to yourself? They cannot be brought back.${later}`
  if (room.kind === 'direct') return `Delete your chat with ${roomName(room)}? Its messages go from all your devices. ${roomName(room)} keeps them.${later}`
  return `Delete ${roomName(room)} for yourself? Its messages go from all your devices, and the others keep them. You stay a member: the chat comes back with the next message.${later}`
}

export async function deleteChat(room: Room, away: boolean) {
  if (await ask(consequence(room), 'Delete chat')) await done(() => remove(room.id, 'me'), away, 'Not deleted')
}

export async function deleteForEveryone(room: Room, away: boolean) {
  const who = room.members === 1 ? '' : ` for all ${room.members} members`
  if (await ask(`Delete ${roomName(room)} for everyone? The chat goes${who}, with everything sent in it. Files shared from Files stay in Files. This cannot be undone.`, 'Delete for everyone')) {
    await done(() => remove(room.id, 'everyone'), away, 'Not deleted')
  }
}

async function remove(id: number, who: 'me' | 'everyone') {
  await api('DELETE', `/talk/rooms/${id}?for=${who}`)
  await refresh()
}
