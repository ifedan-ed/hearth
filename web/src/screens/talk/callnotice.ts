// The key in a call's notice, taken out as the worker opens it
// (docs/talk-format.md, "Calls"), so it never reaches the page. In the
// calls' chunk inside the worker; what it keeps is the worker's.

// CallKey: n is its place in LiveKit's key ring; start the sequence number
// of the call's first notice, which a next key names (its own for a first).
export type CallKey = { raw: Uint8Array; n: number; start: number }

// CallNotices: the keys by "room/seq", and where each notice was seen, by
// its client id.
export type CallNotices = { keys: Map<string, CallKey>; at: Map<string, string> }

// take keeps an opened notice's key. False when the same notice was seen
// under another number: an old one served as a new call's. From then on
// ('') neither gives a key.
export function take(c: CallNotices, room: number, seq: number, client: string, ref: number, p: { notice?: string; n?: unknown }, raw: Uint8Array): boolean {
  const at = `${room}/${seq}`
  const was = c.at.get(client) ?? at
  c.at.set(client, was === at ? at : '')
  if (was !== at) {
    c.keys.delete(was)
    return false
  }
  const first = p.notice === 'call'
  if (raw.length === 32 && (first || p.notice === 'callkey')) c.keys.set(at, { raw, n: first ? 0 : Number(p.n) || 0, start: first ? seq : ref })
  return true
}
