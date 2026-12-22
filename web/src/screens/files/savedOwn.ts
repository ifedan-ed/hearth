// Records this tab's own text saves for fresher (ownSaves.ts). Kept out
// of ownSaves, the lookup, which the editor reads on opening.
import { ownSaves } from './ownSaves'

// savedOwn records that this tab replaced versions `from` of file id with
// etag (size bytes). Earlier versions that led to `from` move on to the
// new one too, so a run of saves still resolves in one lookup.
export function savedOwn(id: number, from: string[], etag: string, size: number) {
  const made = { etag, size }
  for (const [k, v] of ownSaves) if (k.startsWith(id + ' ') && from.includes(v.etag)) ownSaves.set(k, made)
  for (const f of from) if (f && f !== etag) { ownSaves.delete(id + ' ' + f); ownSaves.set(id + ' ' + f, made) }
  // The oldest first in a Map: a long session keeps only recent saves.
  for (const k of ownSaves.keys()) { if (ownSaves.size <= 64) break; ownSaves.delete(k) }
}
