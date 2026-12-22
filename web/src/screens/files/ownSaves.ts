// Versions of text files this tab saved itself, until the folder's
// listing catches up. A reader pins the version its row names (textRead),
// so reopening a file just saved and closed, before the folder was read
// again, asked for the version before the save and said "The file
// changed". fresher gives the row the version this tab's own save made;
// a change made anywhere else still differs from it and is still caught.
// Both halves load with the text editor (textfile.tsx), never with the
// first page or Files' screen.
import type { Item } from './fapi'

// "id version" a save replaced → the version and size the latest save made.
export const ownSaves = new Map<string, { etag: string; size: number }>()

export function fresher(it: Item): Item {
  const s = ownSaves.get(it.id + ' ' + it.etag)
  return s ? { ...it, ...s } : it
}
