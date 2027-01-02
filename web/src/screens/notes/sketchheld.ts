// What a sketch's file holds, for the sketch editor (Sketch.tsx): which
// elements, each at which version. What is on screen and not in it is not
// saved yet, whoever wrote the file last. Apart from Excalidraw's own
// code, so that it can be tested without it.

type El = { id: string; version: number; versionNonce: number; isDeleted: boolean }

// Held is a file's elements, by id, each with the version it has there.
// Deleted ones are in no file.
export type Held = Map<string, string>

const versionOf = (e: El) => `${e.version}:${e.versionNonce}`

export const heldBy = (els: readonly El[]): Held => new Map(els.filter((e) => !e.isDeleted).map((e) => [e.id, versionOf(e)]))

export const sameHeld = (a: Held, b: Held) => a.size === b.size && [...a].every(([id, v]) => b.get(id) === v)

// takenOut are the elements on screen that another person deleted: in the
// file as it was last known (before), gone from it now, and not changed
// here since. Excalidraw's merge keeps them, since a file does not say
// what was deleted, and the next save would bring them back.
export function takenOut(screen: readonly El[], file: readonly El[], before: Held): Set<string> {
  const now = heldBy(file)
  return new Set(screen.filter((e) => !e.isDeleted && !now.has(e.id) && before.get(e.id) === versionOf(e)).map((e) => e.id))
}
