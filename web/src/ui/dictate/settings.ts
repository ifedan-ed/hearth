// A person's Dictate settings, fetched once per page and shared by every
// microphone button on it; the settings screen replaces them when it
// saves, so a new language applies at once.
import { api, type Schemas } from '../../api/client'

export type Dictation = Schemas['Dictation']

let cached: Promise<Dictation> | null = null

/** dictateSettings is the person's settings (one request per page). */
export function dictateSettings(): Promise<Dictation> {
  cached ??= api<Dictation>('GET', '/me/dictate').catch((e: unknown) => {
    cached = null
    throw e
  })
  return cached
}

/** setDictateSettings replaces them after a change. */
export function setDictateSettings(d: Dictation) {
  cached = Promise.resolve(d)
}
