// Starting an open before the click lands (docs/office-speed-capacity.md,
// step 4). A mouse button goes down a tenth of a second or more before the
// click; Files calls start() then, so the open request (POST /office/open)
// is on its way, and the connection to the engine's origin is opening,
// by the time the editor's screen mounts and calls take(). On a distant
// line the connection alone is three round trips (DNS, TCP, TLS) before
// the editor's frame could ask for anything.
//
// take() hands back the open already started for the same file and
// settings, if it is recent, and otherwise starts one. An open started and
// never taken costs one request: it issues a short-lived token and
// changes nothing (internal/office, OpenForPerson).
//
// When the editor kept ready (standby.ts) will take the open, the open
// also asks for the engine's page (OpenRequest.page, internal/office
// page.go): Hearth's server fetches it from the engine, a round trip the
// kept editor would otherwise make after Hearth's answer
// (docs/office-speed-capacity.md, section 8). That page locks the file for
// editing, so such an open starts at the click, not when the button goes
// down (a press may become a drag, or nothing): the press only connects.
import { isDark, isPhone, officeApi, type OfficeSession } from './api'
import { fits } from './standby'

// FRESH: an early open older than this is not used (its token lives
// longer, but a stale one may answer for settings since changed).
const FRESH = 15_000

const pending = new Map<string, { at: number; page: boolean; session: Promise<OfficeSession> }>()
const key = (id: number, mode: 'edit' | 'view', phone: boolean, dark: boolean) => `${id}:${mode}:${phone}:${dark}`

/** preconnect opens a connection to origin, once per page. */
export function preconnect(origin: string | undefined) {
  if (!origin || document.head.querySelector(`link[rel="preconnect"][href="${CSS.escape(origin)}"]`)) return
  const link = document.createElement('link')
  link.rel = 'preconnect'
  // No crossorigin: the editor's frame is a navigation, which uses the
  // credentialed connection pool.
  link.href = origin
  document.head.appendChild(link)
}

/** start begins an open of a file, ahead of take(); page asks for the
 * engine's page with it. */
export function start(id: number, mode: 'edit' | 'view', phone: boolean, dark: boolean, page = false) {
  const k = key(id, mode, phone, dark)
  const was = pending.get(k)
  if (was && performance.now() - was.at < FRESH && (was.page || !page)) return
  const session = officeApi.open(id, mode, phone, dark, page)
  // Its failure is the editor's to show, when it takes it.
  session.catch(() => {})
  pending.set(k, { at: performance.now(), page, session })
}

/** take answers with the open start() began, or a new one. */
export function take(id: number, mode: 'edit' | 'view', phone: boolean, dark: boolean): Promise<OfficeSession> {
  const k = key(id, mode, phone, dark)
  const was = pending.get(k)
  pending.delete(k)
  return was && performance.now() - was.at < FRESH ? was.session : officeApi.open(id, mode, phone, dark)
}

/** startFile is Files' prepare for an office file: connect to the engine
 * and open as editing, with the screen's own phone and theme choice; for
 * the editor kept ready, with the engine's page, at the click only. */
export function startFile(id: number, name: string, origin: string | undefined, when: 'press' | 'open') {
  preconnect(origin)
  const page = fits(name)
  if (page && when === 'press') return
  start(id, 'edit', isPhone(), isDark(), page)
}
