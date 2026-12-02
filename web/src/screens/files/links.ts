// Uploads from a link as this tab knows them (internal/linkupload): the
// ones started here and any the event stream announces ("files.link"),
// kept in one small store that the link dialog and Files' transfers panel
// both read. The store follows the stream once either is shown; nothing
// is asked of the server until there are uploads to follow: then, after
// the stream reconnects (onCatchUp), the list is read once to catch what
// was missed.
import { useEffect, useState } from 'react'
import { api, type Schemas } from '../../api/client'
import { on, onCatchUp } from '../../lib/events'
import { ask } from '../../ui/ui'

export type LinkUpload = Schemas['LinkUpload']

const uploads = new Map<number, LinkUpload>()
const listeners = new Set<() => void>()
let listening = false

const active = (u: LinkUpload) => u.state === 'queued' || u.state === 'running' || u.state === 'cancelling'

function put(u: LinkUpload) {
  const had = uploads.get(u.id)
  // An event from an earlier tick may arrive after the end: an ended
  // upload never goes back to running.
  if (had && !active(had) && active(u)) return
  uploads.set(u.id, u)
  listeners.forEach((l) => l())
}

// listen starts following the stream, once per tab.
function listen() {
  if (listening) return
  listening = true
  on('files.link', (u) => put(u as LinkUpload))
  onCatchUp(() => {
    if (![...uploads.values()].some(active)) return
    void api<Schemas['LinksOutputBody']>('GET', '/files/links').then((r) => (r.uploads ?? []).forEach(put), () => {})
  })
}

/** Start downloading url into the folder; the upload as recorded. */
export async function startLink(url: string, folder: string): Promise<LinkUpload> {
  listen()
  const u = await api<LinkUpload>('POST', '/files/links', { url, folder })
  put(u)
  return u
}

/** Stop an upload. */
export async function cancelLink(id: number) {
  put(await api<LinkUpload>('POST', `/files/links/${id}/cancel`))
}

/** stopDownload asks, then cancels the job on the server (what it
 *  received is removed); false when the person said no. The link dialog
 *  and Files' transfers panel both stop through it, never without the
 *  question. */
export async function stopDownload(u: LinkUpload): Promise<boolean> {
  if (!(await ask(`Stop downloading ${linkName(u)}?`, 'Stop download', true, 'Keep downloading'))) return false
  await cancelLink(u.id)
  return true
}

/** Forget the ended uploads (the panel's Close). */
export function clearLinks() {
  for (const [id, u] of uploads) if (!active(u)) uploads.delete(id)
  listeners.forEach((l) => l())
}

/** The uploads this tab follows, oldest first, redrawn as they change.
 *  Shown anywhere (Files' transfers panel), it follows the stream too: a
 *  download started before this page was opened (another tab, a reload,
 *  a phone) appears with its next progress event, Stop included, and no
 *  request is made for it. */
export function useLinkUploads(): LinkUpload[] {
  const [, redraw] = useState(0)
  useEffect(() => {
    listen()
    const l = () => redraw((n) => n + 1)
    listeners.add(l)
    return () => { listeners.delete(l) }
  }, [])
  return [...uploads.values()].sort((a, b) => a.id - b.id)
}

/** One upload, redrawn as it changes. */
export function useLinkUpload(id: number | null): LinkUpload | null {
  useLinkUploads()
  return id === null ? null : uploads.get(id) ?? null
}

export const linkActive = active

/** What an upload is called before its file has a name: the address's
 *  last part ("report.pdf"), or its host when the path says nothing. */
export function linkName(u: LinkUpload): string {
  if (u.name) return u.name
  try {
    const last = decodeURIComponent(new URL(u.url).pathname.split('/').pop() ?? '')
    return last || u.host
  } catch {
    return u.host
  }
}
