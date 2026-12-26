// Appointments' API (internal/httpapi/appointments.go), and the small
// helpers its screens share: the usual settings of a new booking page and
// durations in words.
import { api, type Schemas } from '../../api/client'

export type Page = Schemas['ApptPage']
export type PageInput = Schemas['ApptPageInput']
export type Rules = Schemas['ApptRules']
export type Span = Schemas['ApptSpan']
export type Booking = Schemas['ApptBooking']
export type Poll = Schemas['ApptPoll']
export type PollInput = Schemas['ApptPollInput']
export type Collection = Schemas['Collection']

export const aapi = {
  pages: () => api<Schemas['ApptPagesOutputBody']>('GET', '/appointments/pages'),
  createPage: (p: PageInput) => api<Page>('POST', '/appointments/pages', p),
  updatePage: (id: number, p: PageInput) => api<Page>('PUT', `/appointments/pages/${id}`, p),
  deletePage: (id: number) => api('DELETE', `/appointments/pages/${id}`),
  bookings: async () => (await api<Schemas['ApptBookingsOutputBody']>('GET', '/appointments/bookings')).bookings ?? [],
  // The past ones, newest first; next asks for the page after ("": none).
  pastBookings: (q: string, after: string) => api<Schemas['ApptPastBookingsOutputBody']>('GET', `/appointments/bookings/past?after=${encodeURIComponent(after)}&q=${encodeURIComponent(q)}`),
  cancelBooking: (id: number) => api<Booking>('POST', `/appointments/bookings/${id}/cancel`),
  // One past booking, or all of them; calendar: their events too.
  deleteBooking: (id: number, calendar: boolean) => api('DELETE', `/appointments/bookings/${id}?calendar=${calendar}`),
  clearPast: (calendar: boolean) => api('DELETE', `/appointments/bookings/past?calendar=${calendar}`),
  polls: async () => (await api<Schemas['ApptPollsOutputBody']>('GET', '/appointments/polls')).polls ?? [],
  poll: (id: number) => api<Poll>('GET', `/appointments/polls/${id}`),
  createPoll: (p: PollInput) => api<Poll>('POST', '/appointments/polls', p),
  updatePoll: (id: number, p: PollInput) => api<Poll>('PUT', `/appointments/polls/${id}`, p),
  deletePoll: (id: number) => api('DELETE', `/appointments/polls/${id}`),
  schedule: (id: number, optionId: number, revision?: string) => api<Poll>('POST', `/appointments/polls/${id}/schedule`, { optionId, revision }),
  removeVote: (id: number, vote: number) => api('DELETE', `/appointments/polls/${id}/votes/${vote}`),
  // The calendars to write to and check: the person's own and shared ones.
  calendars: async () => ((await api<Schemas['CollectionsOutputBody']>('GET', '/pim/collections?kind=calendar')).collections ?? [])
    .filter((c) => (c.components ?? []).includes('VEVENT')),
}

// The usual settings of a new page: half an hour, weekdays nine to five,
// a day's notice of a reminder. The server takes only explicit values.
export function newRules(zone: string, calendars: number[]): Rules {
  const nineToFive = [{ from: '09:00', to: '17:00' }]
  return {
    description: '', durations: [30], location: '', link: '', questions: [], busyCalendars: calendars, zone,
    weekly: [[], nineToFive, nineToFive, nineToFive, nineToFive, nineToFive, []], overrides: [],
    bufferBefore: 0, bufferAfter: 0, minNotice: 240, maxPerDay: 0, horizon: 60, step: 30, reminder: 1440,
    talkMeeting: false,
  }
}

// minutesText says a length: "30 min", "1 h", "1 h 30 min", "2 days".
export function minutesText(m: number): string {
  if (m === 0) return 'None'
  if (m % 1440 === 0) return m === 1440 ? '1 day' : `${m / 1440} days`
  if (m < 60) return `${m} min`
  return m % 60 ? `${Math.floor(m / 60)} h ${m % 60} min` : `${m / 60} h`
}

// The days of the week as the rules number them (Sunday 0), Monday first.
export const weekOrder = [1, 2, 3, 4, 5, 6, 0]

export function dayName(d: number, style: 'long' | 'short' = 'long'): string {
  return new Intl.DateTimeFormat(undefined, { weekday: style, timeZone: 'UTC' }).format(new Date(Date.UTC(2026, 10, 29 + d)))
}

// hoursText sums up the weekly hours: "Mon–Fri 09:00–17:00".
export function hoursText(r: Rules): string {
  const on = weekOrder.filter((d) => (r.weekly[d] ?? []).length > 0)
  if (on.length === 0) return 'No hours'
  const same = on.every((d) => JSON.stringify(r.weekly[d]) === JSON.stringify(r.weekly[on[0]]))
  const spans = (r.weekly[on[0]] ?? []).map((s) => `${s.from}–${s.to}`).join(', ')
  const run = on.length > 1 && on.every((d, i) => i === 0 || weekOrder.indexOf(d) === weekOrder.indexOf(on[i - 1]) + 1)
  const days = run && on.length > 2 ? `${dayName(on[0], 'short')}–${dayName(on[on.length - 1], 'short')}` : on.map((d) => dayName(d, 'short')).join(', ')
  return same ? `${days} ${spans}` : days
}
