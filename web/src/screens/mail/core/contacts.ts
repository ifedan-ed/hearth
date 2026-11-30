/**
 * Which senders are already in the user's Hearth Contacts, looked up in
 * batches and remembered for the page's lifetime.
 */
import { ObservableMap } from './reactive'
import * as nc from './api'

export const known = new ObservableMap<string, boolean>()
const pending = new Set<string>()

export async function checkKnown(addresses: string[]) {
  const ask = [...new Set(addresses.map((a) => a.toLowerCase()))].filter((a) => !known.has(a) && !pending.has(a))
  if (ask.length === 0) return
  ask.forEach((a) => pending.add(a))
  try {
    const result = await nc.lookupContacts(ask)
    for (const a of ask) known.set(a, !!result[a])
  } catch {
    // Without an answer the "save contact" button just stays hidden.
  } finally {
    ask.forEach((a) => pending.delete(a))
  }
}

export async function saveContact(details: Parameters<typeof nc.upsertContact>[0]): Promise<'created' | 'updated'> {
  const r = await nc.upsertContact(details)
  known.set(details.email.toLowerCase(), true)
  return r
}
