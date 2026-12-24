// What this tab holds opened of a chat's pictures, sound and video goes
// with the chat (docs/decisions.md, "Deleting a chat"): deleted here or on
// another device, it leaves the list, or comes back with a new message and
// a later point its history was cleared to. The bytes are only in this
// tab's memory; nothing of them is stored on the device.

type Listed = { id: number; cleared?: number }

// gone compares two lists: the chats whose history went between them. One
// that was in neither (a meeting's) is never among them.
export function gone(before: Listed[], after: Listed[]): number[] {
  const now = new Map(after.map((r) => [r.id, r.cleared ?? 0]))
  return before.filter((r) => (now.get(r.id) ?? Infinity) > (r.cleared ?? 0)).map((r) => r.id)
}
