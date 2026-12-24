// A chat the person deleted that came back with a new message (the list's
// cleared: docs/decisions.md, "Deleting a chat"): what this tab still
// holds of it from before goes, and an open chat loads again. Its own
// chunk, fetched when the list has such a chat.
import { opened, openRoom, roomStates, threadStates, type Room } from './store'

export function drop(rooms: Room[]) {
  for (const r of rooms) {
    const rs = roomStates.get(r.id)
    if (!r.cleared || !rs?.minSeq || rs.minSeq > r.cleared) continue
    roomStates.delete(r.id)
    for (const k of threadStates.keys()) if (k.startsWith(`${r.id}/`)) threadStates.delete(k)
    if (opened === r.id) void openRoom(r.id)
  }
}
