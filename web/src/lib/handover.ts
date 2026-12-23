// Files on their way from one screen to another: a photo chosen in Photos
// that is to go in a mail (screens/immich/use.tsx) waits here while Mail
// opens, and the composer takes it (screens/mail/Composer.tsx). Kept in
// memory only, and taken once.
// A mail begun a minute later is another one: nothing is attached to it.
let waiting: File[] = []
let left = 0

/** Leave files for the composer about to open. */
export function handOver(files: File[]) {
  waiting = files
  left = Date.now()
}

export function takeFiles(): File[] {
  const files = Date.now() - left < 60_000 ? waiting : []
  waiting = []
  return files
}
