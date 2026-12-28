// Files on their way from one screen to another: a photo chosen in Photos
// that is to go in a mail (screens/immich/use.tsx), or the document or PDF
// open now (screens/files/Sending.tsx), waits here while Mail opens and
// begins the mail (screens/mail/Mail.tsx). Kept in memory only,
// and taken once.
import type { Item } from '../screens/files/fapi'

// files: their bytes; item: a file in Files, which the server attaches.
export type Given = { files?: File[]; item?: Item }

// A mail begun a minute later is another one: nothing is attached to it.
let waiting: Given = {}
let left = 0

/** Leave files for the mail about to be begun. */
export function handOver(given: Given) {
  waiting = given
  left = Date.now()
}

export function takeFiles(): Given {
  const given = Date.now() - left < 60_000 ? waiting : {}
  waiting = {}
  return given
}
