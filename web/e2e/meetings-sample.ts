// Sample meetings of every service for the pictures (meetings-look.spec,
// docs-shots.spec): people and things nobody has. What the server really
// gives is meetings.spec's and internal/httpapi TestMeetingsPage's.
import type { Page } from '@playwright/test'

const token = (c: string) => c.repeat(22)
// at gives a day (0: the pictures' today, a Thursday) at a time.
export const TODAY = Date.UTC(2027, 0, 14)
const at = (day: number, clock: string) => new Date(TODAY + day * 86_400_000 + Date.parse(`1970-01-01T${clock}:00Z`)).toISOString()

let n = 0
const meeting = (title: string, day: number, from: string, to: string, more: object = {}) => ({
  key: `m${++n}`, title, start: at(day, from), end: at(day, to), service: 'talk', organiser: 'Alex Morgan', organising: true, repeats: false, now: false,
  state: 'open', token: token('a'), ...more,
})

export const coming = [
  meeting('Garden project: weekly catch-up', 0, '10:00', '10:45', { now: true, repeats: true }),
  meeting('Kitchen plans with Sam', 0, '14:00', '14:30', { service: 'zoom' }),
  meeting('Parents’ evening committee', 0, '18:30', '19:30', { service: 'google_meet', organising: false, organiser: 'Priya Nair' }),
  meeting('Consultation: Kim Lee', 1, '09:15', '09:45', { service: 'bigbluebutton' }),
  meeting('Supplier review', 1, '11:00', '12:00', { service: 'teams', state: 'preparing' }),
  meeting('Book club', 5, '19:00', '20:30', { service: 'link', token: undefined, url: 'https://meet.example.net/book-club', organising: false, organiser: 'Sam Okafor', repeats: true }),
  meeting('Annual general meeting', 12, '10:00', '12:00', { service: 'webex', organising: false, organiser: 'Priya Nair' }),
]
export const past = [
  meeting('Garden project: weekly catch-up', -2, '10:00', '10:45', { people: 6, state: 'ended' }),
  meeting('Extension: first look at the drawings', -3, '15:00', '16:00', { people: 4, recordings: 1, service: 'bigbluebutton', state: 'ended' }),
  meeting('Insurance call', -6, '09:30', '09:50', { service: 'zoom', organising: false, organiser: 'Sam Okafor', state: 'ended' }),
  meeting('Training day', -9, '09:00', '12:30', { people: 11, recordings: 2, service: 'plugnmeet', state: 'ended' }),
  meeting('Consultation: Sam Okafor', -22, '13:00', '13:30', { people: 2, state: 'ended' }),
  meeting('Year in review', -28, '16:00', '17:00', { service: 'teams', organising: false, organiser: 'Priya Nair', state: 'ended' }),
  meeting('Book club', -30, '19:00', '20:30', { service: 'link', token: undefined, organising: false, organiser: 'Sam Okafor', state: 'ended' }),
]
export const opened = {
  ...past[1], zone: 'Europe/London', past: true, event: '1/extension.ics', canDelete: true, recordingComing: false, recordingLikely: false,
  counted: true, files: [{ file: 41, name: 'Extension: first look at the drawings, 11 January 2027.mp4', recordedAt: at(-3, '15:02'), shared: 0, waiting: 3 }],
  came: [{ name: 'Alex Morgan' }, { name: 'Sam Okafor' }, { name: 'Priya Nair' }, { name: 'Kim Lee', guest: true }],
  invited: [{ name: 'Sam Okafor' }, { name: 'Priya Nair' }, { name: 'Jo Bright' }],
}

// showSamples answers the page's requests with these lists, at the
// pictures' own time.
export async function showSamples(page: Page, lists: { coming: object[]; past: object[] } = { coming, past }) {
  await page.clock.setFixedTime(TODAY + 10.1 * 3_600_000)
  await page.route((u) => u.pathname.startsWith('/api/v1/meetings/'), (r) => {
    const last = new URL(r.request().url()).pathname.split('/').at(-1)!
    if (last === 'coming' || last === 'past') return r.fulfill({ json: { meetings: lists[last], zone: 'Europe/London' } })
    // Another than the one written out above: as its line has it.
    const m = [...past, ...coming].find((x) => x.key === last && x.key !== opened.key)
    return r.fulfill({ json: m ? { ...opened, ...m, files: [], came: opened.came.slice(0, 3), past: past.includes(m), canDelete: past.includes(m) && m.organising } : opened })
  })
}
