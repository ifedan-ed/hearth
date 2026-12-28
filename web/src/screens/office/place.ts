// A place in a document as an address says it: /office/7?comment=...
// (a mention's link), ?bookmark=... or ?range=... (the links the editor
// offers to copy). The words here are the address's; the engine's own
// (internal/office mentions.go, OfficePlace) are what they stand for.
import type { Schemas } from '../../api/client'

export type Place = Schemas['OfficePlace']

const words: [string, Place['type']][] = [['comment', 'comment'], ['bookmark', 'bookmark'], ['range', 'internallink']]

/** placeIn is the place an address's query names, if any. */
export function placeIn(search: string): Place | undefined {
  const q = new URLSearchParams(search)
  for (const [word, type] of words) {
    const data = q.get(word)
    if (data) return { type, data }
  }
}

/** linkTo is the address of a place in a document. */
export function linkTo(file: number, place: Place): string {
  const word = words.find(([, type]) => type === place.type)?.[0]
  return `${location.origin}/office/${file}${word ? `?${word}=${encodeURIComponent(place.data)}` : ''}`
}
