// When this tab says the person is typing: at most every three seconds in
// each room, counted anew from each message sent. The message takes the
// line away on the others' screens, so the next one is said however soon
// it is begun; one time for every room and message left a short message
// after another, or a second chat, unsaid.
const told = new Map<number, number>()

// sayTyping: whether to say it in this room now (never said there: NaN,
// so yes).
export function sayTyping(room: number, now = Date.now()) {
  if (now - told.get(room)! < 3000) return false
  told.set(room, now)
  return true
}

export const typingSent = (room: number) => void told.delete(room)
