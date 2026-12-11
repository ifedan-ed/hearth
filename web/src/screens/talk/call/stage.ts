// Who is large in a call's speaker view (LiveView.tsx's Stage): whoever
// shares a screen, else the one speaking now, else the one who spoke
// last, else the first other person. Its own module so it is tested
// without LiveKit's client.

// Who is one tile's person, as far as the choice needs them.
type Speaker = { isLocal: boolean; isSpeaking: boolean; lastSpokeAt?: Date | undefined }

// mainOf picks the large tile. A pause in someone's speech keeps them
// large: LiveKit says isSpeaking for a second or so at a time, and going
// by that alone put the first person back between two sentences of
// anyone else, so the large picture flapped in every call of three or
// more.
export function mainOf<T extends { p: Speaker; screen: boolean }>(tiles: T[]): T | undefined {
  const others = tiles.filter((t) => !t.p.isLocal)
  const spoke = (t: T) => t.p.lastSpokeAt?.getTime() ?? 0
  const last = others.reduce<T | undefined>((a, b) => (a && spoke(a) >= spoke(b) ? a : b), undefined)
  return tiles.find((t) => t.screen) ?? others.find((t) => t.p.isSpeaking) ?? last ?? tiles[0]
}

// A large meeting's grid shows a page of tiles at a time (LiveView.tsx;
// LiveKit sends no picture for a tile not drawn). arrange keeps every
// tile where it was from one draw to the next (prev: the keys in their
// last order; newcomers at the end), with shared screens and oneself
// first, and brings whoever speaks (mainOf) onto the first page when they
// are past it, in the place of the first page's person who spoke longest
// ago: the speaker is always in view and nobody else moves.
export function arrange<T extends { key: string; p: Speaker; screen: boolean }>(prev: string[], tiles: T[], size: number): T[] {
  const byKey = new Map(tiles.map((t) => [t.key, t]))
  const seen = new Set(prev)
  const kept = [...prev.filter((k) => byKey.has(k)).map((k) => byKey.get(k)!), ...tiles.filter((t) => !seen.has(t.key))]
  const pinned = (t: T) => t.screen || t.p.isLocal
  const order = [...kept.filter((t) => t.screen), ...kept.filter((t) => !t.screen && t.p.isLocal), ...kept.filter((t) => !pinned(t))]
  const main = mainOf(tiles)
  const at = main ? order.indexOf(main) : -1
  if (at < size) return order
  const spoke = (t: T) => t.p.lastSpokeAt?.getTime() ?? 0
  let out = -1
  for (let i = 0; i < Math.min(size, order.length); i++) {
    if (pinned(order[i]) || order[i].p.isSpeaking) continue
    if (out < 0 || spoke(order[i]) < spoke(order[out])) out = i
  }
  if (out < 0) return order
  ;[order[out], order[at]] = [order[at], order[out]]
  return order
}
