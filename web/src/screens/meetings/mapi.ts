// Meetings' API (internal/httpapi/meetings.go) and the small helpers its
// views share: a meeting's service in words, its length and its days.
import { api, type Schemas } from '../../api/client'
import { currentBoot } from '../../lib/boot'
import { browserZone, formatDay, validZone } from '../calendar/tz'
import type { ConferenceChoice } from '../shared/conferences'
import { meetingPage, providerName } from '../shared/providers'

export type Meeting = Schemas['Meeting']
export type Person = Schemas['MeetingPerson']
export type Recording = Schemas['MeetingRecording']
export type Detail = Schemas['MeetingOutputBody']
export type List = Schemas['MeetingsOutputBody']

const enc = encodeURIComponent

export const mapi = {
  coming: () => api<List>('GET', '/meetings/coming'),
  // Newest first; q finds by title, next asks for the page after.
  past: (q = '', after = '') => api<List>('GET', `/meetings/past?q=${enc(q)}&after=${enc(after)}`),
  get: (key: string) => api<Detail>('GET', `/meetings/${enc(key)}`),
  start: (body: Schemas['MeetNowInputBody']) => api<Schemas['MeetNowOutputBody']>('POST', '/meetings', body),
  remove: (key: string) => api('DELETE', `/meetings/${enc(key)}`),
  hide: (key: string) => api('POST', `/meetings/${enc(key)}/remove`),
  shareRecording: (key: string, file: number) => api<Detail>('POST', `/meetings/${enc(key)}/recordings/${file}/share`),
}

// has: the person has this app. One that is switched off is no place to go.
export const has = (id: string) => !!currentBoot()?.apps?.some((a) => a.id === id)

// bookingPage is where a meeting's booking is kept, '' without one.
export const bookingPage = (m: Pick<Detail, 'booking' | 'past'>) =>
  m.booking && has('appointments') ? `/appointments/bookings${m.past ? '/past' : ''}?booking=${m.booking}` : ''

export const zoneOf = (z: string | undefined) => (z && validZone(z) ? z : browserZone())

// serviceName is who holds a meeting, as it is called everywhere else. An
// address of somebody's own is named by its service where the address says
// it, and is a video link otherwise.
export const serviceName = (m: Pick<Meeting, 'service'>) => m.service === 'talk' ? 'Hearth Talk' : providerName(m.service) ?? 'Video link'

// address is where a meeting is joined: Hearth's page for it, or the
// organiser's own link.
export const address = (m: Pick<Meeting, 'token' | 'service' | 'url'>) =>
  m.token ? location.origin + meetingPage(m.token, m.service === 'talk' ? undefined : m.service) : m.url ?? ''

// lengthText: "45 min", "1 h", "1 h 30 min"; days for a long one.
export function lengthText(m: Pick<Meeting, 'start' | 'end'>): string {
  const min = Math.round((Date.parse(m.end) - Date.parse(m.start)) / 60_000)
  if (!(min > 0)) return ''
  if (min >= 1440) return min < 2880 ? '1 day' : `${Math.round(min / 1440)} days`
  const h = Math.floor(min / 60)
  return [h && `${h} h`, min % 60 && `${min % 60} min`].filter(Boolean).join(' ')
}

// dayName: Today, Tomorrow, or the day, with the year when it is another.
export function dayName(day: string, today: string, tomorrow: string): string {
  if (day === today) return 'Today'
  if (day === tomorrow) return 'Tomorrow'
  return formatDay(day, { weekday: 'long', day: 'numeric', month: 'long', ...(day.slice(0, 4) !== today.slice(0, 4) ? { year: 'numeric' } : {}) })
}

// Service is one to start a meeting with now.
export type Service = { value: string; label: string }

// services are the ones this person can start a meeting with: Hearth's
// own first, then those ready in the list the editors use.
export function services(options: ConferenceChoice[]): Service[] {
  const boot = currentBoot()
  return [
    ...(boot?.talkMeetings ? [{ value: 'talk', label: 'Hearth Talk' }] : []),
    ...options.filter((o) => !o.disabled).map(({ value, label }) => ({ value, label })),
    ...(boot?.plugNmeet ? [{ value: 'plugnmeet', label: 'plugNmeet' }] : []),
  ]
}
