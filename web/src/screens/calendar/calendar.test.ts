import { describe, expect, it } from 'vitest'
import { movedOccurrence, placeDay, placeLanes, snap } from './layout'
import { addDays, addMonths, hourLabel, daysBetween, instantOf, offsetAt, parseWall, startOfWeek, wallAt, wallString, weekday } from './tz'
import { describeRule, parseRule, presetOn, ruleString } from './rrule'
import { cancelsText, eventColours, isInvitation, palette } from './capi'

describe('zones', () => {
  it('reads wall clocks and offsets across summer time', () => {
    const winter = Date.UTC(2026, 0, 15, 12)
    const summer = Date.UTC(2026, 6, 15, 12)
    expect(offsetAt(winter, 'Europe/Berlin')).toBe(3600_000)
    expect(offsetAt(summer, 'Europe/Berlin')).toBe(7200_000)
    expect(wallAt(summer, 'America/New_York').h).toBe(8)
  })
  it('turns wall times into instants, gaps and repeats included', () => {
    expect(instantOf(parseWall('2026-07-01T09:30:00'), 'Europe/Berlin')).toBe(Date.UTC(2026, 6, 1, 7, 30))
    // 02:30 on 29 March does not exist in Berlin: the time after the gap.
    expect(instantOf(parseWall('2026-03-29T02:30:00'), 'Europe/Berlin')).toBe(Date.UTC(2026, 2, 29, 1, 30))
    // 02:30 on 25 October happens twice: the first.
    expect(instantOf(parseWall('2026-10-25T02:30:00'), 'Europe/Berlin')).toBe(Date.UTC(2026, 9, 25, 0, 30))
    expect(wallString(wallAt(Date.UTC(2026, 6, 1, 7, 30), 'Europe/Berlin'))).toBe('2026-07-01T09:30:00')
  })
  it.each([
    ['Pacific/Auckland', '02:30', '03:30'],
    ['Pacific/Chatham', '03:15', '04:15'],
  ])('uses the first repeated time and moves a skipped time forward in %s', (zone, local, afterGap) => {
    const first = instantOf(parseWall(`2027-04-04T${local}:00`), zone)
    expect(first).toBe(Date.UTC(2027, 3, 3, 13, 30))
    expect(wallAt(first, zone)).toEqual(wallAt(first + 3600_000, zone))
    const skipped = instantOf(parseWall(`2027-09-26T${local}:00`), zone)
    expect(skipped).toBe(Date.UTC(2027, 8, 25, 14, 30))
    expect(wallString(wallAt(skipped, zone))).toBe(`2027-09-26T${afterGap}:00`)
  })
  it('does day arithmetic without zones', () => {
    expect(addDays('2026-03-28', 2)).toBe('2026-03-30')
    expect(addDays('2026-12-31', 1)).toBe('2027-01-01')
    expect(addMonths('2026-01-31', 1)).toBe('2026-02-28')
    expect(daysBetween('2026-02-27', '2026-03-02')).toBe(3)
    expect(weekday('2026-11-23')).toBe(1)
    expect(startOfWeek('2026-11-26', 1)).toBe('2026-11-23')
    expect(startOfWeek('2026-11-26', 0)).toBe('2026-11-22')
  })
})

describe('layout', () => {
  it('only treats a meeting as an invitation when someone else organized it and invited me', () => {
    const meeting = { organizer: 'host@example.org', myPartStat: 'ACCEPTED' }
    expect(isInvitation(meeting)).toBe(true)
    expect(isInvitation({ ...meeting, iOrganize: true })).toBe(false)
    expect(isInvitation({ organizer: meeting.organizer })).toBe(false)
    expect(isInvitation(null)).toBe(false)
  })

  it.each([
    ['2027-03-27T08:00:00Z', '2027-03-28T07:00:00.000Z'],
    ['2027-10-30T07:00:00Z', '2027-10-31T08:00:00.000Z'],
  ])('moves the displayed 09:00 slot across the clock change from %s', (start, expected) => {
    const original = {
      start, end: new Date(Date.parse(start) + 3600_000).toISOString(),
      title: 'Review', calendarId: 1, uri: 'review.ics', etag: 'a', busy: true,
      invited: false, private: false, recurring: false, allDay: false,
    }
    const moved = movedOccurrence(original, { days: 1, minutes: 0, resize: false }, 'Europe/Berlin')
    expect(moved.start).toBe(expected)
    expect(Date.parse(moved.end) - Date.parse(moved.start)).toBe(3600_000)
    const longer = movedOccurrence(moved, { days: 0, minutes: 30, resize: true }, 'Europe/Berlin')
    expect(longer.start).toBe(expected)
    expect(Date.parse(longer.end) - Date.parse(longer.start)).toBe(5400_000)
    const earlier = movedOccurrence(moved, { days: 0, minutes: -600, resize: false }, 'Europe/Berlin')
    expect(wallString(wallAt(Date.parse(earlier.start), 'Europe/Berlin'))).toBe(start.slice(0, 10) + 'T23:00:00')
  })

  it('puts overlapping events side by side and widens where free', () => {
    const p = placeDay([
      { item: 'a', start: 540, end: 600 },
      { item: 'b', start: 570, end: 630 },
      { item: 'c', start: 600, end: 660 },
      { item: 'd', start: 720, end: 780 },
    ])
    const by = Object.fromEntries(p.map((x) => [x.item, x]))
    expect(by.a.cols).toBe(2)
    expect(by.b.col).toBe(1)
    expect(by.c.col).toBe(0)
    expect(by.d.cols).toBe(1)
    expect(by.d.span).toBe(1)
  })
  it('stacks multi-day spans in lanes', () => {
    const l = placeLanes([{ item: 'long', from: -2, to: 3 }, { item: 'x', from: 1, to: 1 }, { item: 'y', from: 4, to: 9 }], 7)
    const by = Object.fromEntries(l.map((x) => [x.item, x]))
    expect(by.long).toMatchObject({ from: 0, to: 3, lane: 0, clippedStart: true, clippedEnd: false })
    expect(by.x.lane).toBe(1)
    expect(by.y).toMatchObject({ from: 4, to: 6, lane: 0, clippedEnd: true })
    expect(snap(52)).toBe(45)
  })
})

describe('repeat rules', () => {
  it('ends on the last day in the zone of the event', () => {
    const daily = { freq: 'DAILY' as const, interval: 1, byDay: [], until: '2026-12-31' }
    // 20:00 on the 31st in New York is the next day in UTC.
    expect(ruleString(daily, 'America/New_York')).toBe('FREQ=DAILY;UNTIL=20270101T045959Z')
    // 08:00 on 1 January in Tokyo is still the 31st in UTC.
    expect(ruleString(daily, 'Asia/Tokyo')).toBe('FREQ=DAILY;UNTIL=20261231T145959Z')
    expect(ruleString(daily, null)).toBe('FREQ=DAILY;UNTIL=20261231')
    expect(ruleString(daily, '')).toBe('FREQ=DAILY;UNTIL=20261231T235959')
    for (const zone of ['America/New_York', 'Asia/Tokyo', 'UTC']) expect(parseRule(ruleString(daily, zone), zone)!.until).toBe('2026-12-31')
  })
  it('keeps several days of the month', () => {
    const r = parseRule('FREQ=MONTHLY;BYMONTHDAY=1,15')!
    expect(ruleString({ ...r, count: 3 })).toBe('FREQ=MONTHLY;COUNT=3;BYMONTHDAY=1,15')
    expect(describeRule('FREQ=MONTHLY;BYMONTHDAY=1,15')).toBe('Custom repeat')
  })
  it('a quick choice follows the day', () => {
    expect(presetOn('FREQ=WEEKLY;BYDAY=MO', '2026-12-07', '2026-12-08')).toBe('FREQ=WEEKLY;BYDAY=TU')
    expect(presetOn('FREQ=MONTHLY;BYDAY=-1MO', '2026-12-28', '2026-12-08')).toBe('FREQ=MONTHLY;BYDAY=2TU')
    expect(presetOn('FREQ=WEEKLY;BYDAY=MO,TU,WE,TH,FR', '2026-12-07', '2026-12-08')).toBe('FREQ=WEEKLY;BYDAY=MO,TU,WE,TH,FR')
    expect(presetOn('FREQ=WEEKLY;INTERVAL=2;BYDAY=MO', '2026-12-07', '2026-12-08')).toBe('FREQ=WEEKLY;INTERVAL=2;BYDAY=MO')
  })
  it('reads and writes rules', () => {
    const r = parseRule('FREQ=WEEKLY;INTERVAL=2;BYDAY=MO,WE;UNTIL=20261231T225959Z')
    expect(r).toMatchObject({ freq: 'WEEKLY', interval: 2, byDay: ['MO', 'WE'], until: '2026-12-31' })
    expect(ruleString({ freq: 'DAILY', interval: 1, byDay: [], count: 5 })).toBe('FREQ=DAILY;COUNT=5')
    expect(describeRule('FREQ=WEEKLY;BYDAY=MO,WE')).toMatch(/Weekly on Mon, Wed/)
    expect(describeRule('FREQ=MONTHLY;INTERVAL=3;COUNT=4')).toBe('Every 3 months, 4 times')
  })
})

describe('hourLabel', () => {
  it('drops the minutes on a twelve-hour clock, so it fits the phone grid', () => {
    expect(hourLabel(10, 'en-US')).toBe('10 AM')
    expect(hourLabel(13, 'en-US')).toBe('1 PM')
  })
  it('writes hours and minutes on a 24-hour clock', () => {
    expect(hourLabel(9, 'de-DE')).toBe('09:00')
    expect(hourLabel(13, 'en-GB')).toBe('13:00')
  })
})

describe('event colours', () => {
  const ratio = (a: string, b: string) => {
    const lum = (h: string) => {
      const n = parseInt(h.slice(1), 16)
      const f = (c: number) => { const s = c / 255; return s <= 0.03928 ? s / 12.92 : ((s + 0.055) / 1.055) ** 2.4 }
      return 0.2126 * f(n >> 16) + 0.7152 * f((n >> 8) & 255) + 0.0722 * f(n & 255)
    }
    const [x, y] = [lum(a), lum(b)].sort((p, q) => q - p)
    return (x + 0.05) / (y + 0.05)
  }
  it('every palette colour and a pale one read at 4.5:1', () => {
    for (const c of [...palette, '#ffeb3b', '#a3e635', '#0082c9']) {
      const { background, color } = eventColours(c)
      expect(ratio(background, color), c).toBeGreaterThanOrEqual(4.5)
    }
  })
  it('keeps a colour that already reads, and darkens Hearth blue only a little', () => {
    expect(eventColours('#1d4ed8').background).toBe('#1d4ed8')
    expect(eventColours('#ffeb3b')).toEqual({ background: '#ffeb3b', color: '#1f1b16' })
    const blue = eventColours('#0082c9').background
    expect(blue).not.toBe('#0082c9')
    expect(parseInt(blue.slice(5), 16)).toBeGreaterThan(170)
  })
})

describe('what a deleted calendar cancels', () => {
  it('says each combination, and one as one', () => {
    expect(cancelsText({ bookings: 0, meetings: 0 })).toBe('')
    expect(cancelsText({ bookings: 1, meetings: 0 })).toBe(' 1 upcoming booking is cancelled and the visitor is told.')
    expect(cancelsText({ bookings: 3, meetings: 0 })).toBe(' 3 upcoming bookings are cancelled and the visitors are told.')
    expect(cancelsText({ bookings: 0, meetings: 1 })).toBe(' 1 upcoming meeting is cancelled and the people invited are told.')
    expect(cancelsText({ bookings: 0, meetings: 2 })).toBe(' 2 upcoming meetings are cancelled and the people invited are told.')
    expect(cancelsText({ bookings: 1, meetings: 1 })).toBe(' 1 upcoming booking and 1 upcoming meeting are cancelled, and the people invited are told.')
    expect(cancelsText({ bookings: 3, meetings: 2 })).toBe(' 3 upcoming bookings and 2 upcoming meetings are cancelled, and the people invited are told.')
  })
})
