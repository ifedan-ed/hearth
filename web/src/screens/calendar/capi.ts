// The calendar's calls to Hearth's API, and the shapes they use.
import { api, csrfToken, ApiError, type Schemas } from '../../api/client'

export type Collection = Schemas['Collection']
export type Occ = Schemas['View']
export type Ev = Schemas['Event']
export type Alarm = Schemas['Alarm']
export type Attendee = Schemas['Attendee']
export type Busy = Schemas['Busy']
export type Scope = 'all' | 'this' | 'following'
export type ImportResult = Schemas['EventImport']
export type Suggestion = Schemas['Suggestion']
export type CollectionShare = Schemas['CollectionShare']

const enc = encodeURIComponent

export const capi = {
  collections: async () => (await api<Schemas['CollectionsOutputBody']>('GET', '/pim/collections')).collections ?? [],
  events: async (from: number, to: number, signal?: AbortSignal) => {
    const q = `from=${enc(new Date(from).toISOString())}&to=${enc(new Date(to).toISOString())}`
    const r = await fetch(`/api/v1/pim/events?${q}`, { credentials: 'same-origin', signal })
    if (!r.ok) {
      const d = await r.json().catch(() => ({}))
      throw new ApiError(r.status, d.code ?? 'error', d.message ?? '')
    }
    return ((await r.json()) as Schemas['ViewsOutputBody']).events ?? []
  },
  event: (cal: number, uri: string, rid?: string) =>
    api<Ev>('GET', `/pim/calendars/${cal}/events/${enc(uri)}${rid ? `?recurrenceId=${enc(rid)}` : ''}`),
  create: (cal: number, ev: Partial<Ev>) => api<Ev>('POST', `/pim/calendars/${cal}/events`, ev),
  update: (cal: number, uri: string, ev: Ev, scope: Scope, rid?: string, etag?: string) =>
    api<Ev>('PUT', `/pim/calendars/${cal}/events/${enc(uri)}`, { event: ev, scope, recurrenceId: rid || undefined, etag: etag || undefined }),
  remove: (cal: number, uri: string, scope: Scope, rid?: string, etag?: string) =>
    api('DELETE', `/pim/calendars/${cal}/events/${enc(uri)}?scope=${scope}${rid ? `&recurrenceId=${enc(rid)}` : ''}${etag ? `&etag=${enc(etag)}` : ''}`),
  move: (cal: number, uri: string, to: number, etag?: string) => api<Ev>('POST', `/pim/calendars/${cal}/events/${enc(uri)}/move`, { to, etag }),
  respond: (cal: number, uri: string, partStat: string, rid?: string, etag?: string) =>
    api<Ev>('POST', `/pim/calendars/${cal}/events/${enc(uri)}/respond`, { partStat, recurrenceId: rid || undefined, etag }),
  importICS: async (cal: number, file: Blob) => {
    const r = await fetch(`/api/v1/pim/calendars/${cal}/import`, {
      method: 'POST', body: file, credentials: 'same-origin', headers: { 'Content-Type': 'text/calendar', 'X-CSRF-Token': csrfToken() },
    })
    const d = await r.json().catch(() => ({}))
    if (!r.ok) throw new ApiError(r.status, d.code ?? 'error', d.message ?? '')
    return d as ImportResult
  },
  exportURL: (cal: number) => `/api/v1/pim/calendars/${cal}/export`,
  freeBusy: async (attendees: string[], from: number, to: number) =>
    (await api<Schemas['FreeBusyOutputBody']>('POST', '/pim/free-busy', { attendees, from: new Date(from).toISOString(), to: new Date(to).toISOString() })).attendees ?? [],
  suggest: async (q: string) => (await api<Schemas['AttendeeSearchOutputBody']>('GET', `/pim/attendees?q=${enc(q)}`)).people ?? [],
  createCollection: (body: Record<string, unknown>) => api<Collection>('POST', '/pim/collections', body),
  updateCollection: (id: number, body: Record<string, unknown>) => api<Collection>('PATCH', `/pim/collections/${id}`, body),
  deleteCollection: (id: number) => api('DELETE', `/pim/collections/${id}`),
  // What deleting a calendar cancels, to add to the question before it.
  cancels: async (id: number) => cancelsText(await api<Schemas['Upcoming']>('GET', `/pim/collections/${id}/bookings`)),
  shares: async (id: number) => (await api<Schemas['PimSharesOutputBody']>('GET', `/pim/collections/${id}/shares`)).shares ?? [],
  share: (id: number, type: string, withId: number, writable: boolean) => api<CollectionShare>('POST', `/pim/collections/${id}/shares`, { type, withId, writable }),
  unshare: (id: number, share: number) => api('DELETE', `/pim/collections/${id}/shares/${share}`),
  publish: (id: number, on: boolean) => api<Schemas['PublishOutputBody']>('POST', `/pim/collections/${id}/publish`, { on }),
  timeZone: async () => (await api<Schemas['TimeZoneBody']>('GET', '/me/timezone')).timeZone,
  setTimeZone: (timeZone: string) => api('PUT', '/me/timezone', { timeZone }),
  recipients: (q: string) => api<Schemas['Recipients']>('GET', `/shares/recipients?q=${enc(q)}`),
}

// cancelsText says what goes with a calendar and who hears of it, '' for
// nothing.
export function cancelsText({ bookings, meetings }: Schemas['Upcoming']): string {
  const b = `${bookings} upcoming booking${bookings === 1 ? '' : 's'}`
  const m = `${meetings} upcoming meeting${meetings === 1 ? '' : 's'}`
  if (bookings && meetings) return ` ${b} and ${m} are cancelled, and the people invited are told.`
  if (bookings) return bookings === 1 ? ` ${b} is cancelled and the visitor is told.` : ` ${b} are cancelled and the visitors are told.`
  if (meetings) return ` ${m} ${meetings === 1 ? 'is' : 'are'} cancelled and the people invited are told.`
  return ''
}

// DECK_CALENDAR is the calendar id Deck's due cards carry here: not a
// collection, read only; opening one opens the card in Deck.
export const DECK_CALENDAR = -1

// deckDue are the open Deck cards in a range, as calendar entries in
// their board's colour: from the card's start to its due time, or the
// half hour up to the due time when it has no start.
export async function deckDue(from: number, to: number, signal?: AbortSignal): Promise<Occ[]> {
  const q = `from=${enc(new Date(from).toISOString())}&to=${enc(new Date(to).toISOString())}`
  const r = await fetch(`/api/v1/deck/due?${q}`, { credentials: 'same-origin', signal })
  if (!r.ok) return []
  const d = (await r.json()) as Schemas['DeckDueOutBody']
  return (d.cards ?? []).map((c) => {
    const end = Date.parse(c.dueAt)
    const start = c.startAt && Date.parse(c.startAt) < end ? c.startAt : new Date(end - 30 * 60_000).toISOString()
    return {
      calendarId: DECK_CALENDAR, uri: `deck-${c.boardId}-${c.id}`, title: c.title, start, end: c.dueAt,
      allDay: false, busy: false, invited: false, recurring: false, etag: '', color: '#' + c.boardColor, location: c.board,
    }
  })
}

// isCalendar: a collection whose events show in the calendar.
export function isCalendar(c: Collection): boolean {
  return c.kind !== 'addressbook' && (c.components ?? []).includes('VEVENT')
}

// The server recognizes both the account address and the user's own
// mailbox. The editor and all drag handles must agree on who may edit.
export function isInvitation(o: Pick<Occ, 'organizer' | 'myPartStat' | 'iOrganize'> | null): boolean {
  return !!o?.organizer && !!o.myPartStat && !o.iOrganize
}

/** The relative luminance (WCAG) of #rrggbb, or null when it is not one. */
function luminance(hex: string): number | null {
  const m = /^#?([0-9a-f]{6})/i.exec(hex || '')
  if (!m) return null
  const n = parseInt(m[1], 16)
  const lin = (c: number) => {
    const s = c / 255
    return s <= 0.03928 ? s / 12.92 : ((s + 0.055) / 1.055) ** 2.4
  }
  return 0.2126 * lin(n >> 16) + 0.7152 * lin((n >> 8) & 255) + 0.0722 * lin(n & 255)
}

const DARK_TEXT = '#1f1b16'
const contrast = (a: number, b: number) => (Math.max(a, b) + 0.05) / (Math.min(a, b) + 0.05)

// textOn picks black or white text for a background colour.
export function textOn(hex: string): string {
  const l = luminance(hex)
  if (l === null) return '#fff'
  return l > 0.45 ? DARK_TEXT : '#ffffff'
}

/**
 * eventColours: an event block in its calendar's colour with text that
 * reads at 4.5:1. Dark text where it reads best; else white on the colour
 * darkened just enough (white on Hearth's blue #0082c9 was 4.2:1), as
 * theming darkens the accent for its buttons.
 */
export function eventColours(hex: string): { background: string; color: string } {
  const l = luminance(hex)
  if (l === null) return { background: hex, color: '#ffffff' }
  const dark = luminance(DARK_TEXT)!
  if (contrast(l, dark) >= 4.5 && contrast(l, dark) >= contrast(l, 1)) return { background: hex, color: DARK_TEXT }
  const n = parseInt(hex.replace('#', '').slice(0, 6), 16)
  for (let k = 0; k <= 60; k += 2) {
    const f = 1 - k / 100
    const c = [n >> 16, (n >> 8) & 255, n & 255].map((v) => Math.round(v * f))
    const out = '#' + c.map((v) => v.toString(16).padStart(2, '0')).join('')
    if (contrast(luminance(out)!, 1) >= 4.5) return { background: out, color: '#ffffff' }
  }
  return { background: hex, color: '#ffffff' }
}

// The colours offered for calendars (the first is the default).
export const palette = ['#0082c9', '#c2410c', '#15803d', '#7c3aed', '#be185d', '#0f766e', '#b45309', '#4b5563', '#2563eb', '#dc2626']
