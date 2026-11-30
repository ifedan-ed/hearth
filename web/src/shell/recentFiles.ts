// The files changed last, for the launcher (shell/Launcher.tsx).
//
// Asked for on intent, never in the background: when the pointer comes
// over the launcher's button, a finger or the mouse presses it, it takes
// the focus, or Ctrl+K is pressed (Header.tsx calls wantRecentFiles). That
// is before the launcher draws, so opening it asks for nothing and the
// list is usually there with it. Home asks for all its widgets in one
// request, recent files among them, and offers that answer here, so Home
// makes the request once. A file changed (the event stream) only marks
// the list stale; it is asked for again at the next intent, or after a
// pause while the launcher is open. Nothing is fetched while a person
// types elsewhere (Notes' typing budget counts every request).
import { useSyncExternalStore } from 'react'
import { api, type Schemas } from '../api/client'
import { on } from '../lib/events'

export type RecentFile = Schemas['FileItem']

// As many as the launcher lists.
export const RECENT_FILES = 5
// A burst of changes (an upload of many files) is one refetch while the
// launcher is open, this long after the last of them.
const SETTLE_MS = 3000

// The window event by which the dashboard (widgets/data.tsx) offers an
// answer that holds the list; its detail is the answer's promise. An event
// rather than an import, which would make the bundler split a first-page
// chunk in two.
export const RECENT_FILES_EVENT = 'hearth:recent-files'

let files: RecentFile[] | null = null
// Whether the list may be out of date (nothing asked yet, or a file
// changed since).
let stale = true
// The answer being waited for, from here or from the dashboard.
let pending: Promise<void> | null = null
// The launcher's subscriptions: there while it is open.
const listeners = new Set<() => void>()

function set(list: RecentFile[]) {
  files = list.slice(0, RECENT_FILES)
  listeners.forEach((l) => l())
}

// take waits for one answer and keeps its list; a failed one leaves the
// list as it was (a convenience: without it, none) and stale.
function take(answer: Promise<{ recentFiles?: RecentFile[] }>) {
  stale = false
  const p: Promise<void> = answer.then(
    (r) => set(r.recentFiles ?? []),
    () => { stale = true; set(files ?? []) },
  ).finally(() => { if (pending === p) pending = null })
  pending = p
}

/** wantRecentFiles asks for the list unless it is current or on its way. */
export function wantRecentFiles() {
  if (!stale || pending) return
  // Files' Recent, cut to the launcher's five.
  take(api<{ items: RecentFile[] }>('GET', `/files/recent?limit=${RECENT_FILES}`).then((r) => ({ recentFiles: r.items })))
}

const offered = (e: Event) => take((e as CustomEvent<Promise<{ recentFiles?: RecentFile[] }>>).detail)

/**
 * startRecentFiles listens for the dashboard's answers and for file
 * changes (the shell calls it once the person is signed in), and returns
 * how to stop.
 */
export function startRecentFiles(): () => void {
  window.addEventListener(RECENT_FILES_EVENT, offered)
  let settle: ReturnType<typeof setTimeout> | undefined
  const off = on('files', () => {
    stale = true
    clearTimeout(settle)
    if (listeners.size > 0) settle = setTimeout(wantRecentFiles, SETTLE_MS)
  })
  return () => {
    window.removeEventListener(RECENT_FILES_EVENT, offered)
    off()
    clearTimeout(settle)
    files = null
    stale = true
    pending = null
  }
}

/** useRecentFiles is the list as it stands: null until first fetched. */
export function useRecentFiles(): RecentFile[] | null {
  return useSyncExternalStore((l) => {
    listeners.add(l)
    return () => listeners.delete(l)
  }, () => files)
}

// Where a file opens in Files.
export const fileHref = (path: string) => '/files/all' + path.split('/').map(encodeURIComponent).join('/')
