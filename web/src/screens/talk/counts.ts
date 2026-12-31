// A sequence counts everything, including edits and reactions. The
// room's unread badge counts only written messages outside threads.
// A receipt can get here before the message or the list it refers to.
// unreadMark: the person marked the chat unread; reading it, on any
// device, takes the mark away.
type Counts = { lastSeq: number; readSeq: number; msgs: number; unread: number; readMsgs?: number; unreadMark?: boolean }
const covered = (r: Counts) => r.readMsgs ?? r.msgs - r.unread

/** Keep any progress the stream made while opening a room list. */
export function fromList(next: Counts, old: Counts | undefined) {
  const msgs = Math.max(next.msgs, old?.msgs ?? 0)
  const readMsgs = Math.max(covered(next), old ? covered(old) : 0)
  return {
    lastSeq: Math.max(next.lastSeq, old?.lastSeq ?? 0),
    readSeq: Math.max(next.readSeq, old?.readSeq ?? 0),
    msgs, readMsgs, unread: Math.max(0, msgs - readMsgs),
  }
}

/** A read event gives the exact number read. The HTTP answer names
 * only the sequence, enough to clear the badge at the end of a room. */
export function receipt<T extends Counts>(r: T, seq: number, n?: number) {
  if (seq < r.readSeq) return r
  const readMsgs = Math.max(covered(r), n ?? 0, seq >= r.lastSeq ? r.msgs : 0)
  return { ...r, unreadMark: undefined, readSeq: seq, readMsgs, unread: Math.max(0, r.msgs - readMsgs) }
}

/** Each message's number is absolute. Counting notifications instead
 * would count a second copy, or one already in a list, twice. Older
 * servers send no number, so only a new sequence can add to the count.
 * later: one of the person's own, sent at its time: what came before it is
 * as unread as it was. */
export function delivery(r: Counts, seq: number, n: number | undefined, written: boolean, mine: boolean, later = false) {
  const arrived = written && (n === undefined ? seq > r.lastSeq : n > r.msgs)
  const msgs = arrived ? n ?? r.msgs + 1 : r.msgs
  const lastSeq = Math.max(r.lastSeq, seq)
  if (mine && later && (r.unread > 0 || r.unreadMark)) {
    const read = covered(r) + (arrived ? 1 : 0)
    return { arrived, counts: { lastSeq, readSeq: r.readSeq, msgs, readMsgs: read, unread: Math.max(0, msgs - read) } }
  }
  const readSeq = mine ? Math.max(r.readSeq, seq) : r.readSeq
  const readMsgs = Math.max(covered(r), readSeq >= lastSeq ? msgs : 0, readSeq >= seq ? n ?? 0 : 0)
  return { arrived, counts: { lastSeq, readSeq, msgs, readMsgs, unread: Math.max(0, msgs - readMsgs) } }
}
