/**
 * "Add to calendar": events a message describes, for the user to confirm.
 * Nothing here writes anything; it only proposes.
 *
 * Two sources, in order of trust:
 * 1. schema.org JSON-LD in the HTML (airlines, hotels, restaurants, ticket
 *    shops and Google's "Email markup" put reservations there): exact
 *    times with offsets, places, flight numbers.
 * 2. The text: a date and a time in the same sentence ("on 14 December at
 *    23:15", "Thursday at 10:30", "2026-12-03 14:00"). Strict on purpose:
 *    both a date and a time are needed, quoted replies and past dates are
 *    ignored, and numeric dates are only taken in the unambiguous ISO form
 *    (03/04 could be March or April), so a stray number never becomes an
 *    event.
 *
 * A sentence that names a deadline ("expires on", "due by", "the offer
 * ends") is a deadline, offered as a task or a reminder at that time, not
 * as a one-hour event. Whether a suggestion is saved already and the
 * message's video meeting link come from the server (checkHints).
 */

export interface EventHint {
  title: string
  /** Local wall time "YYYY-MM-DDTHH:mm" in `timezone`, or "YYYY-MM-DD" for all-day. */
  start: string
  end: string
  allDay: boolean
  location: string
  /** IANA zone the wall times are in. */
  timezone: string
  source: 'markup' | 'text'
  /** event: a thing that happens; deadline: a time something must be done by. */
  kind: 'event' | 'deadline'
  /** The booking's own identifier (markup), kept as the event's UID. */
  uid?: string
  /** A video meeting link, put in as the event's URL and offered as Join. */
  url?: string
}

const MONTHS: Record<string, number> = {
  jan: 1, january: 1, feb: 2, february: 2, mar: 3, march: 3, apr: 4, april: 4, may: 5, jun: 6, june: 6,
  jul: 7, july: 7, aug: 8, august: 8, sep: 9, sept: 9, september: 9, oct: 10, october: 10, nov: 11, november: 11, dec: 12, december: 12,
}
const WEEKDAYS: Record<string, number> = { sunday: 0, sun: 0, monday: 1, mon: 1, tuesday: 2, tue: 2, tues: 2, wednesday: 3, wed: 3, thursday: 4, thu: 4, thurs: 4, friday: 5, fri: 5, saturday: 6, sat: 6 }

const pad = (n: number) => String(n).padStart(2, '0')

/** Wall time of an instant in a zone, "YYYY-MM-DDTHH:mm". */
export function wallTime(at: Date, timezone: string): string {
  const parts = Object.fromEntries(new Intl.DateTimeFormat('en-CA', {
    timeZone: timezone, year: 'numeric', month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit', hourCycle: 'h23',
  }).formatToParts(at).map((p) => [p.type, p.value]))
  return `${parts.year}-${parts.month}-${parts.day}T${parts.hour}:${parts.minute}`
}

function addMinutes(local: string, minutes: number): string {
  const d = new Date(`${local}:00Z`)
  d.setUTCMinutes(d.getUTCMinutes() + minutes)
  return d.toISOString().slice(0, 16)
}

// ---------------------------------------------------------------------------
// 1. JSON-LD

type Thing = Record<string, any>

/** The texts of the JSON-LD blocks, found in one pass whatever the HTML is. */
function ldJson(html: string): string[] {
  const out: string[] = []
  const open = /<script\b([^<>]*)>/gi
  const close = /<\/script\s*>/gi
  for (let m: RegExpExecArray | null; (m = open.exec(html));) {
    close.lastIndex = open.lastIndex
    const end = close.exec(html)
    if (!end) break
    if (/\btype\s*=\s*["']?application\/ld\+json/i.test(m[1])) out.push(html.slice(open.lastIndex, end.index))
    open.lastIndex = close.lastIndex
  }
  return out
}

/** A name from markup: text, or the text of a JSON-LD value object; else nothing. */
function words(v: any): string {
  if (typeof v === 'string' || typeof v === 'number') return String(v)
  return v && typeof v === 'object' && '@value' in v ? words(v['@value']) : ''
}

/**
 * The JSON-LD blocks of an HTML mail, read with a pattern over the raw
 * text: the page's Trusted Types rule keeps unsanitised HTML from ever
 * being parsed into a document, and the sanitiser drops these blocks.
 */
function things(html: string): Thing[] {
  const out: Thing[] = []
  for (const text of ldJson(html)) {
    try {
      const raw = text.replace(/^\s*<!--/, '').replace(/-->\s*$/, '')
      const json = JSON.parse(raw)
      const queue = Array.isArray(json) ? json : [json]
      for (const item of queue) {
        if (item && typeof item === 'object') {
          if (Array.isArray(item['@graph'])) queue.push(...item['@graph'])
          else out.push(item)
        }
      }
    } catch {
      // Broken markup is ignored; the text may still say enough.
    }
  }
  return out
}

const typeOf = (t: Thing): string => words(Array.isArray(t['@type']) ? t['@type'][0] : t['@type'])

/** The address of an online event's VirtualLocation, if it is one. */
function virtualUrl(p: any): string {
  const list = Array.isArray(p) ? p : [p]
  for (const l of list) {
    if (l && typeof l === 'object' && typeOf(l) === 'VirtualLocation' && typeof l.url === 'string' && /^https:\/\//i.test(l.url)) return l.url
  }
  return ''
}

function placeName(p: any): string {
  if (!p) return ''
  if (Array.isArray(p)) return p.map(placeName).filter(Boolean).join(', ')
  if (typeof p === 'string') return p
  if (typeOf(p) === 'VirtualLocation') return ''
  const address = p.address
  const addr = typeof address === 'string' ? address : address ? [address.streetAddress, address.addressLocality, address.addressCountry?.name ?? address.addressCountry].map(words).filter(Boolean).join(', ') : ''
  return [words(p.name), addr].filter(Boolean).join(', ')
}

/**
 * An ISO date-time from markup as a wall time in the viewer's zone (or a
 * date for all-day). Any other way of writing one is left to the text.
 */
function markupTime(value: unknown, timezone: string): { at: string, allDay: boolean } | null {
  if (typeof value !== 'string' || !value) return null
  const d = new Date(value)
  if (Number.isNaN(d.getTime())) return null
  if (/^\d{4}-\d{2}-\d{2}$/.test(value)) return { at: value, allDay: true }
  if (!/^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}/.test(value)) return null
  // Without an offset the time is local to the place; taken as the viewer's.
  return { at: /[zZ]|[+-]\d\d:?\d\d$/.test(value) ? wallTime(d, timezone) : value.slice(0, 16), allDay: false }
}

export function fromMarkup(html: string, timezone: string): EventHint[] {
  const out: EventHint[] = []
  let id = ''
  let url = ''
  const push = (title: string, startRaw: unknown, endRaw: unknown, location: string, defaultMinutes = 60, part = '') => {
    const start = markupTime(startRaw, timezone)
    if (!start || !title) return
    const end = markupTime(endRaw, timezone)
    const allDay = start.allDay
    out.push({
      title, location, timezone, source: 'markup', allDay, kind: 'event',
      start: start.at,
      end: end ? end.at : allDay ? start.at : addMinutes(start.at, defaultMinutes),
      ...(id ? { uid: id + part } : {}),
      ...(url ? { url } : {}),
    })
  }
  for (const t of things(html)) {
    const type = typeOf(t)
    const f = t.reservationFor ?? {}
    // A booking's number (or the thing's own @id) identifies it: the event
    // added from it keeps it as its UID, so it is found again later.
    const ref = t.reservationNumber ?? t['@id'] ?? f['@id']
    id = typeof ref === 'string' || typeof ref === 'number' ? String(ref).slice(0, 200) : ''
    url = virtualUrl(t.location ?? f.location)
    if (type === 'FlightReservation') {
      const flight = `${words(f.airline?.iataCode)} ${words(f.flightNumber)}`.trim()
      const route = [f.departureAirport?.iataCode ?? f.departureAirport?.name, f.arrivalAirport?.iataCode ?? f.arrivalAirport?.name].map(words).filter(Boolean).join(' → ')
      push(['Flight', flight, route].filter(Boolean).join(' '), f.departureTime, f.arrivalTime, placeName(f.departureAirport))
    } else if (type === 'LodgingReservation') {
      push(`${words(f.name) || 'Hotel'} check-in`, t.checkinTime ?? t.checkinDate, null, placeName(f), 60, '-in')
      push(`${words(f.name) || 'Hotel'} check-out`, t.checkoutTime ?? t.checkoutDate, null, placeName(f), 60, '-out')
    } else if (type === 'FoodEstablishmentReservation') {
      push(`Table at ${words(f.name) || 'restaurant'}`, t.startTime, t.endTime, placeName(f), 120)
    } else if (type === 'EventReservation') {
      push(words(f.name) || 'Event', f.startDate, f.endDate, placeName(f.location), 120)
    } else if (type === 'RentalCarReservation') {
      push(`Car pick-up${words(t.pickupLocation?.name) && `: ${words(t.pickupLocation.name)}`}`, t.pickupTime, null, placeName(t.pickupLocation), 30)
    } else if (type === 'TrainReservation' || type === 'BusReservation') {
      const from = words(f.departureStation?.name ?? f.departureBusStop?.name)
      const to = words(f.arrivalStation?.name ?? f.arrivalBusStop?.name)
      push([type === 'TrainReservation' ? 'Train' : 'Bus', words(f.trainNumber ?? f.busNumber), from && to ? `${from} → ${to}` : ''].filter(Boolean).join(' '), f.departureTime, f.arrivalTime, from)
    } else if (/Event$/.test(type) && t.startDate) {
      push(words(t.name) || 'Event', t.startDate, t.endDate, placeName(t.location), 120)
    }
  }
  return out
}

// ---------------------------------------------------------------------------
// 2. Text

const MONTH = '(jan(?:uary)?|feb(?:ruary)?|mar(?:ch)?|apr(?:il)?|may|june?|july?|aug(?:ust)?|sep(?:t(?:ember)?)?|oct(?:ober)?|nov(?:ember)?|dec(?:ember)?)'
const WEEKDAY = '(monday|tuesday|wednesday|thursday|friday|saturday|sunday|mon|tues?|wed|thurs?|fri|sat|sun)'
const DATE_PATTERNS: RegExp[] = [
  // 14 December 2026, 14 Dec, 14th of December
  new RegExp(`\\b(\\d{1,2})(?:st|nd|rd|th)?(?:\\s+of)?\\s+${MONTH}\\.?(?:,?\\s+(\\d{4}))?\\b`, 'i'),
  // December 14, 2026 / Dec 14
  new RegExp(`\\b${MONTH}\\.?\\s+(\\d{1,2})(?:st|nd|rd|th)?(?:,?\\s+(\\d{4}))?\\b`, 'i'),
  // 2026-12-14
  /\b(\d{4})-(\d{2})-(\d{2})\b/,
  // on Thursday / next Thursday
  new RegExp(`\\b(?:on|next|this)\\s+${WEEKDAY}\\b`, 'i'),
  /\b(tomorrow)\b/i,
]
const TIME = /\b(?:at\s+)?(\d{1,2})(?:[:.](\d{2}))?\s*(am|pm|a\.m\.|p\.m\.)?(?=\b|\s|$)/gi

interface Found { y?: number, m?: number, d?: number, weekday?: number, tomorrow?: boolean, index: number, length: number }

function findDate(sentence: string): Found | null {
  for (const [i, re] of DATE_PATTERNS.entries()) {
    const m = sentence.match(re)
    if (!m || m.index === undefined) continue
    const base = { index: m.index, length: m[0].length }
    if (i === 0) return { ...base, d: +m[1], m: MONTHS[m[2].toLowerCase().replace('.', '')], y: m[3] ? +m[3] : undefined }
    if (i === 1) return { ...base, m: MONTHS[m[1].toLowerCase().replace('.', '')], d: +m[2], y: m[3] ? +m[3] : undefined }
    if (i === 2) return { ...base, y: +m[1], m: +m[2], d: +m[3] }
    if (i === 3) return { ...base, weekday: WEEKDAYS[m[1].toLowerCase()] }
    return { ...base, tomorrow: true }
  }
  return null
}

/**
 * The clock time that goes with the date: "10:30", "10.30 am", "3 pm",
 * "at 15:00". Bare numbers ("at 3") are not times. The closest to either
 * edge of the date wins ("at 23:15 on 14 December and lands at 05:40" is
 * 23:15).
 */
function findTime(sentence: string, dateStart: number, dateEnd: number): { h: number, min: number } | null {
  let best: { h: number, min: number, distance: number } | null = null
  for (const m of sentence.matchAll(TIME)) {
    const hasMinutes = m[2] !== undefined
    const ampm = m[3]?.toLowerCase().replace(/\./g, '')
    if (!hasMinutes && !ampm) continue
    let h = +m[1]
    const min = hasMinutes ? +m[2] : 0
    if (h > 23 || min > 59) continue
    if (ampm === 'pm' && h < 12) h += 12
    if (ampm === 'am' && h === 12) h = 0
    const at = m.index ?? 0
    const distance = at >= dateEnd ? at - dateEnd : Math.max(0, dateStart - (at + m[0].length))
    if (distance <= 80 && (!best || distance < best.distance)) best = { h, min, distance }
  }
  return best ? { h: best.h, min: best.min } : null
}

/**
 * Words that make a time a deadline: "expires", "due", "deadline", "ends",
 * "closes", "by" (right before the date or time: "by 5 pm on Friday",
 * "renew by 14 March at 17:00"), "until", "no later than".
 */
const DEADLINE = /\b(expir(?:es|y|ing|ation)|due|deadline|ends?|ending|closes?|closing|no later than|until)\b|\bby\s+(?=(?:\d|the\b|on\b|mon|tue|wed|thu|fri|sat|sun|jan|feb|mar|apr|may|jun|jul|aug|sep|oct|nov|dec|tomorrow|midnight|noon))/i

/** Whether a sentence names its date and time as a deadline. */
export function isDeadline(sentence: string): boolean {
  return DEADLINE.test(sentence)
}

/** The message's own text without quoted history and signatures' noise. */
function ownText(text: string): string {
  const lines: string[] = []
  for (const line of text.replace(/\r\n/g, '\n').split('\n')) {
    if (/^\s*>/.test(line)) continue
    // The start of a quoted reply: stop.
    if (/^On .+ wrote:\s*$/.test(line) || /^-{2,}\s*(Original|Forwarded) Message/i.test(line)) break
    lines.push(line)
  }
  return lines.join('\n')
}

/**
 * Events in the text. `received` anchors relative dates ("Thursday"), and
 * no suggestion is made for a day before it.
 */
export function fromText(subject: string, text: string, received: Date, timezone: string): EventHint[] {
  const out: EventHint[] = []
  const today = wallTime(received, timezone).slice(0, 10)
  const sentences = `${subject}.\n${ownText(text)}`.split(/(?<=[.!?])\s+|\n+/).filter((s) => s.trim().length > 6)
  const seen = new Set<string>()
  for (const sentence of sentences) {
    const date = findDate(sentence)
    if (!date) continue
    const time = findTime(sentence, date.index, date.index + date.length)
    if (!time) continue
    const [ty, tm, td] = today.split('-').map(Number)
    let y = date.y ?? ty
    let mo = date.m ?? tm
    let d = date.d ?? td
    if (date.weekday !== undefined || date.tomorrow) {
      const base = new Date(Date.UTC(ty, tm - 1, td))
      const ahead = date.tomorrow ? 1 : ((date.weekday! - base.getUTCDay() + 7) % 7) || 7
      base.setUTCDate(base.getUTCDate() + ahead)
      y = base.getUTCFullYear()
      mo = base.getUTCMonth() + 1
      d = base.getUTCDate()
    } else if (date.y === undefined && `${y}-${pad(mo)}-${pad(d)}` < today) {
      // "14 December" read in late December means next year.
      y += 1
    }
    const check = new Date(Date.UTC(y, mo - 1, d))
    if (check.getUTCMonth() !== mo - 1 || check.getUTCDate() !== d) continue
    const start = `${y}-${pad(mo)}-${pad(d)}T${pad(time.h)}:${pad(time.min)}`
    if (start.slice(0, 10) < today || seen.has(start)) continue
    seen.add(start)
    const deadline = isDeadline(sentence)
    // A deadline is a moment (a task's due time, a reminder), not an hour.
    out.push({ title: cleanSubject(subject), start, end: deadline ? start : addMinutes(start, 60), allDay: false, location: '', timezone, source: 'text', kind: deadline ? 'deadline' : 'event' })
    if (out.length >= 2) break
  }
  return out
}

function cleanSubject(subject: string): string {
  return subject.replace(/^(\s*(re|fwd?|aw|wg|reminder|confirmation|confirmed)\s*:\s*)+/i, '').trim() || 'Event'
}

/** Markup first; the text only when the markup says nothing. */
export function eventHints(subject: string, html: string, text: string, received: Date, timezone: string): EventHint[] {
  const marked = html ? fromMarkup(html, timezone) : []
  return marked.length ? marked.slice(0, 4) : fromText(subject, text, received, timezone)
}
