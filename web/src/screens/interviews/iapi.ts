// Interview days' API (internal/httpapi/interviews.go) and the small
// helpers its views share. A day's times are minutes after midnight in the
// day's own zone; a person's own page has instants.
import { api, type Schemas } from '../../api/client'

export type Day = Schemas['InterviewDay']
export type Brief = Schemas['InterviewBrief']
export type Person = Schemas['InterviewPerson']
export type Room = Schemas['InterviewRoom']
export type Event = Schemas['InterviewEvent']
export type Place = Schemas['InterviewPlace']
export type Named = Schemas['InterviewNamed']
export type Settings = Schemas['InterviewSettings']
export type Scores = Schemas['InterviewScores']
export type ScoreRow = Schemas['InterviewRow']
export type Criterion = Schemas['InterviewCriterion']
export type MyPage = Schemas['InterviewPage']
export type Overview = Schemas['InterviewOverview']
export type RoomNow = Schemas['InterviewRoomNow']
export type Whereabouts = Schemas['InterviewWhereabouts']
export type MyItem = Schemas['InterviewPageItem']
export type Season = Schemas['InterviewSeason']
export type SeasonBrief = Schemas['InterviewSeasonBrief']
export type Ranking = Schemas['InterviewRanking']
export type Ranked = Schemas['InterviewRankedRow']
export type Listed = Schemas['InterviewListed']

const at = (id: number) => `/interviews/${id}`
const of = (season: number) => `/interview-seasons/${season}`

export const iapi = {
  days: () => api<{ days: Brief[] }>('GET', '/interviews').then((r) => r.days),
  create: (body: Schemas['InterviewNew']) => api<Day>('POST', '/interviews', body),
  get: (id: number) => api<Day>('GET', at(id)),
  save: (id: number, body: Settings) => api<Day>('PUT', at(id), body),
  remove: (id: number) => api('DELETE', at(id)),
  addApplicants: (id: number, people: Named[]) => api<Day>('POST', `${at(id)}/applicants`, { people }),
  saveApplicant: (id: number, person: number, body: Schemas['InterviewApplicantChange']) => api<Day>('PUT', `${at(id)}/applicants/${person}`, body),
  removeApplicant: (id: number, person: number) => api<Day>('DELETE', `${at(id)}/applicants/${person}`),
  newLink: (id: number, person: number) => api<Day>('POST', `${at(id)}/people/${person}/link`),
  // room 0: a new one.
  saveRoom: (id: number, room: number, body: Schemas['InterviewRoomChange']) => api<Day>(room ? 'PUT' : 'POST', `${at(id)}/rooms${room ? `/${room}` : ''}`, body),
  removeRoom: (id: number, room: number) => api<Day>('DELETE', `${at(id)}/rooms/${room}`),
  workOut: (id: number) => api<Day>('POST', `${at(id)}/timetable`),
  // applicant 0: nobody; fixed false gives the place back to be worked out.
  place: (id: number, room: number, round: number, applicant: number, fixed = true) => api<Day>('PUT', `${at(id)}/timetable`, { room, round, applicant, fixed }),
  // person: only this one, again.
  send: (id: number, person = 0) => api<Schemas['InterviewSent']>('POST', `${at(id)}/send${person ? `?person=${person}` : ''}`),
  join: (id: number, item: string) => api<{ link: string }>('POST', `${at(id)}/items/${item}/join`).then((r) => r.link),
  // The day as it stands, and what its organiser does about it.
  now: (id: number) => api<Overview>('GET', `${at(id)}/now`),
  tell: (id: number, to: { person?: number; room?: number }, text: string) => api('POST', `${at(id)}/messages`, { ...to, text }),
  endRoom: (id: number, room: number) => api<Day>('POST', `${at(id)}/rooms/${room}/end`),
  move: (id: number, room: number, applicant: number) => api<Day>('POST', `${at(id)}/rooms/${room}/applicant`, { applicant }),
  scores: (id: number) => api<Scores>('GET', `${at(id)}/scores`),
  scoring: (id: number, body: Schemas['InterviewScoringChange']) => api<Scores>('PATCH', `${at(id)}/scores`, body),
  setApplication: (id: number, person: number, file: File) => api<Day>('PUT', `${at(id)}/applicants/${person}/application`, undefined, { raw: file, type: 'application/pdf' }),
  dropApplication: (id: number, person: number) => api<Day>('DELETE', `${at(id)}/applicants/${person}/application`),
  seasons: () => api<{ seasons: SeasonBrief[] }>('GET', '/interview-seasons').then((r) => r.seasons),
  newSeason: (title: string) => api<Season>('POST', '/interview-seasons', { title }),
  season: (id: number) => api<Season>('GET', of(id)),
  saveSeason: (id: number, title: string, notice: number) => api<Season>('PUT', of(id), { title, notice }),
  removeSeason: (id: number) => api('DELETE', of(id)),
  list: (id: number, people: Named[]) => api<Season>('POST', `${of(id)}/applicants`, { people }),
  // What is absent stays: day 0 is none.
  saveListed: (id: number, applicant: number, body: Schemas['InterviewListedChange']) => api<Season>('PUT', `${of(id)}/applicants/${applicant}`, body),
  removeListed: (id: number, applicant: number) => api<Season>('DELETE', `${of(id)}/applicants/${applicant}`),
  // places 0: the day is not open to applicants.
  places: (id: number, day: number, places: number) => api<Season>('PUT', `${of(id)}/days/${day}`, { places }),
  // applicant 0: everybody who has neither a date nor the mail.
  invite: (id: number, applicant = 0) => api<Schemas['InterviewInviteSent']>('POST', `${of(id)}/invite`, { applicant }),
  newDatesLink: (id: number, applicant: number) => api<Season>('POST', `${of(id)}/applicants/${applicant}/link`),
  seenChanges: (day: number) => api<Day>('DELETE', `${at(day)}/changes`),
  ranking: (id: number) => api<Ranking>('GET', `${of(id)}/scores`),
  // blind: how the list was that key is from.
  rank: (id: number, body: { key: number; to: number; blind: boolean }) => api<Ranking>('PUT', `${of(id)}/scores/order`, body),
  showNames: (id: number) => api<Ranking>('DELETE', `${of(id)}/scores/blind`),
  // season 0: out of the one it is in.
  putInSeason: (day: number, season: number) => api<Day>('PUT', `${at(day)}/season`, { season }),
  read: (file: File) => api<{ people: Named[] }>('POST', '/interviews/read', undefined, { raw: file, type: 'application/octet-stream' }).then((r) => r.people),
}

const clocks = new Intl.DateTimeFormat(undefined, { hour: 'numeric', minute: '2-digit', timeZone: 'UTC' })

// clock is a time of the day as this browser writes times.
export const clock = (minutes: number) => clocks.format(minutes * 60_000)

// wall and minutesOf are a time field's "09:30" and back; NaN for none.
export const wall = (minutes: number) => `${String(Math.floor(minutes / 60)).padStart(2, '0')}:${String(minutes % 60).padStart(2, '0')}`
export function minutesOf(value: string): number {
  const [h, m] = value.split(':').map(Number)
  return h * 60 + m
}

// zoneName is a zone's town: "New York" of America/New_York.
export const zoneName = (zone: string) => zone.split('/').at(-1)!.replaceAll('_', ' ')

export const settingsOf = (d: Day): Settings =>
  ({ title: d.title, day: d.day, zone: d.zone, starts: d.starts, length: d.length, gap: d.gap, each: d.each, events: d.events })

// itemOf names a thing on the day to the server.
export const itemOf = (x: { event: Event } | { room: number; round: number }) => 'event' in x ? `e${x.event.id}` : `r${x.room}-${x.round}`

// Line is a row of the timetable: a round, or what everybody does.
export type Line = { at: number; round: number } | { at: number; event: Event }

// linesOf is a day in order. What everybody does comes first at one time.
export function linesOf(d: Day): Line[] {
  const lines: Line[] = [...d.events.map((event) => ({ at: event.starts, event })), ...d.rounds.map((at, round) => ({ at, round }))]
  return lines.sort((a, b) => a.at - b.at || ('event' in a ? -1 : 1) - ('event' in b ? -1 : 1))
}

// parsePeople reads people typed or pasted, one a line: a name and an
// address in either order, between commas, semicolons, tabs or <>; before
// <address>, as mail programs write it, the whole is the name.
export function parsePeople(text: string): Named[] {
  return text.split('\n').flatMap((line) => {
    const mail = /^\s*"?([^<"]*[^<"\s,])"?[\s,]*<\s*([^<>\s]+@[^<>\s]+)\s*>[\s,;]*$/.exec(line)
    if (mail) return [{ name: mail[1], email: mail[2] }]
    const parts = line.split(/[,;\t<>]/).map((p) => p.trim()).filter(Boolean)
    const email = parts.find((p) => p.includes('@')) ?? ''
    const name = parts.find((p) => p !== email) ?? email.split('@')[0]
    return name ? [{ name, email }] : []
  })
}

// keyOf names a person's own thing while the same people are in it: somebody
// else brought into an interview makes it another one, with a call of its own.
export const keyOf = (it: MyItem) => `${it.id} ${it.with.join()}`

export const writePeople = (people: Named[]) => people.map((p) => (p.email ? p.name.includes(',') ? `${p.name} <${p.email}>` : `${p.name}, ${p.email}` : p.name)).join('\n')

// Standing is where one of a person's own things stands at a time.
export type Standing = 'past' | 'open' | 'soon' | 'later'

// standing: open is when they may come in; soon, within the half hour
// before, is when the page gets their camera ready.
export function standing(it: MyItem, now: number): Standing {
  const closes = Date.parse(it.closes ?? it.end)
  if (now >= closes) return 'past'
  const opens = Date.parse(it.opens ?? it.start)
  if (now >= opens) return 'open'
  return opens - now <= 30 * 60_000 ? 'soon' : 'later'
}
