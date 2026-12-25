// The ways to meet a booking page offers, as its editor holds them: every
// way there is, each ticked or not, in the owner's order. The server
// keeps them in Rules.meet, or, for a page with one, in the fields from
// before there could be several (internal/appointments/ways.go); both are
// read here, and one way is written back as those fields.
import type { Schemas } from '../../api/client'
import type { ConferenceChoice } from '../shared/conferences'
import { holdsVisitors, providerName } from '../shared/providers'
import type { Rules } from './aapi'

export type Way = Schemas['ApptWay']

// Row is one way in the editor. wide: a video meeting that also names a
// place (pages from before could); the field stays there to be emptied.
export type Row = { way: Way; on: boolean; wide?: boolean }

// The usual order; connected services come before plugNmeet
// and the owner's own link (withServices).
const kinds: Way['kind'][] = ['place', 'call', 'callMe', 'talk', 'plugnmeet', 'link']

export const rowKey = (w: Way) => (w.kind === 'conference' ? w.provider ?? '' : w.kind)

const names: Record<Way['kind'], string> = {
  place: 'In person', call: 'Phone, I call them', callMe: 'Phone, they call me', talk: 'Hearth Talk', plugnmeet: 'plugNmeet',
  link: 'Own video link', conference: 'Meeting service',
}

export const wayName = (w: Way) => (w.kind === 'conference' && providerName(w.provider)) || names[w.kind]

// records: the service can record at all (the rules' plugNmeetRecording is
// the one meeting's, whichever of the two it is).
export const records = (w: Way) => w.kind === 'plugnmeet' || w.provider === 'bigbluebutton'

// holds: visitors of this way can be kept waiting by Hearth, so the page
// can say that they are.
export const holds = (w: Way) => w.kind === 'talk' || w.kind === 'plugnmeet' || (w.kind === 'conference' && !!w.provider && holdsVisitors(w.provider))

// readWays gives the ways a page has, as the server's Rules.Ways does.
export function readWays(r: Rules): Way[] {
  if (r.meet?.length) return r.meet
  const at = r.location ? { location: r.location } : {}
  if (r.callback) return [{ kind: 'call' }]
  if (r.talkMeeting) return [{ kind: 'talk', ...at }]
  if (r.plugNmeet) return [{ kind: 'plugnmeet', ...at, ...(r.plugNmeetRecording ? { recording: true } : {}) }]
  if (r.conferenceProvider) return [{ kind: 'conference', provider: r.conferenceProvider, connectionId: r.conferenceConnectionId, ...at, ...(r.plugNmeetRecording ? { recording: true } : {}) }]
  if (r.link) return [{ kind: 'link', link: r.link, ...at }]
  return r.location ? [{ kind: 'place', ...at }] : []
}

// rowsOf is the editor's list: the page's ways first, then the others.
export function rowsOf(r: Rules): Row[] {
  const on = readWays(r).map((way) => ({ way, on: true, wide: way.kind !== 'place' && !!way.location }))
  const has = new Set(on.map((x) => rowKey(x.way)))
  return [...on, ...kinds.filter((k) => !has.has(k)).map((kind) => ({ way: { kind }, on: false }))]
}

// withServices adds the services that can be chosen now, before plugNmeet
// and the owner's own link, keeping the order made so far.
export function withServices(rows: Row[], options: ConferenceChoice[]): Row[] {
  const has = new Set(rows.map((x) => rowKey(x.way)))
  const more: Row[] = options.filter((o) => !has.has(o.provider)).map((o) => ({ way: { kind: 'conference', provider: o.provider }, on: false }))
  const at = rows.findIndex((x) => (x.way.kind === 'plugnmeet' || x.way.kind === 'link') && !x.on)
  return at < 0 ? [...rows, ...more] : [...rows.slice(0, at), ...more, ...rows.slice(at)]
}

// move swaps a ticked way with the ticked one before or after it.
export function move(rows: Row[], key: string, by: -1 | 1): Row[] {
  const i = rows.findIndex((x) => rowKey(x.way) === key)
  let j = i + by
  while (rows[j] && !rows[j].on) j += by
  if (!rows[j]) return rows
  const out = [...rows]
  ;[out[i], out[j]] = [out[j], out[i]]
  return out
}

// writeWays puts the ticked ways into the rules. One way goes into the
// older fields alone, so a page with one is stored as it always was.
export function writeWays(r: Rules, rows: Row[]): Rules {
  const ways = rows.filter((x) => x.on).map((x) => x.way)
  const { meet: _, conferenceProvider: _p, conferenceConnectionId: _c, plugNmeetRecording: _r, ...rest } = r
  const none = { ...rest, location: '', link: '', callback: false, talkMeeting: false, plugNmeet: false }
  if (ways.length > 1 || ways[0]?.kind === 'callMe') return { ...none, meet: ways }
  if (!ways.length) return none
  const [w] = ways
  return {
    ...none, location: w.kind === 'call' ? '' : w.location ?? '', link: w.kind === 'link' ? w.link ?? '' : '',
    callback: w.kind === 'call', talkMeeting: w.kind === 'talk', plugNmeet: w.kind === 'plugnmeet',
    ...(records(w) && w.recording ? { plugNmeetRecording: true } : {}),
    ...(w.kind === 'conference' ? { conferenceProvider: w.provider as Rules['conferenceProvider'], conferenceConnectionId: w.connectionId } : {}),
  }
}

// draft is the page for its preview: what a visitor sees before booking,
// without links, numbers or accounts, and short enough for an address.
export function draft(title: string, r: Rules, rows: Row[]): string {
  const ways = rows.filter((x) => x.on).map(({ way: { kind, location, provider, recording } }) => ({ kind, location, provider, recording }))
  const { meet: _m, link: _l, location: _o, conferenceProvider: _p, conferenceConnectionId: _c, callback: _b, talkMeeting: _t, plugNmeet: _n, plugNmeetRecording: _r, ...rest } = r
  const today = new Date().toISOString().slice(0, 10)
  const page = (overrides: Rules['overrides']) => JSON.stringify({ title, rules: {
    ...rest, meet: ways, description: r.description.slice(0, 1000), overrides, questions: r.questions.map((q) => ({ ...q, label: q.label || '…' })) } })
  const full = page(r.overrides.filter((o) => o.date >= today).slice(0, 60))
  return encodeURIComponent(full).length > 7000 ? page([]) : full
}
