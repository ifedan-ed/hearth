// Home's days: an all-day event and a due date are the day written, in
// any zone; a time is its day in the person's zone.
import { afterEach, describe, expect, it } from 'vitest'
import { byDay, dayName, dueDate, setHomeZone, until } from './parts'

afterEach(() => setHomeZone(''))

const allDay = { start: '2027-01-05T00:00:00Z', end: '2027-01-06T00:00:00Z', day: '2027-01-05', endDay: '2027-01-06', allDay: true } as Parameters<typeof until>[0]

describe('the days of Home', () => {
  // 15:00 on the day before, and on the day, there.
  for (const [zone, before, on] of [
    ['America/New_York', '2027-01-04T20:00:00Z', '2027-01-05T20:00:00Z'],
    ['Pacific/Pago_Pago', '2027-01-05T02:00:00Z', '2027-01-06T02:00:00Z'],
    ['Pacific/Auckland', '2027-01-04T02:00:00Z', '2027-01-05T02:00:00Z'],
    ['Pacific/Kiritimati', '2027-01-04T01:00:00Z', '2027-01-05T01:00:00Z'],
  ]) {
    it(`takes a written day as it stands in ${zone}`, () => {
      setHomeZone(zone)
      expect(byDay([allDay], new Date(before)).map((g) => g.day)).toEqual(['Tomorrow'])
      expect(until(allDay, new Date(before))).toBe('Tomorrow')
      expect(byDay([allDay], new Date(on)).map((g) => g.day)).toEqual(['Today'])
      expect(until(allDay, new Date(on))).toBe('Now')
      expect(dayName(dueDate('2027-01-05')!, new Date(on))).toBe('Today')
    })
  }
  it("takes a time's day in the person's zone", () => {
    setHomeZone('America/New_York')
    const e = { start: '2027-01-05T01:00:00Z', end: '2027-01-05T02:00:00Z', allDay: false } as Parameters<typeof until>[0]
    expect(byDay([e], new Date('2027-01-04T20:00:00Z'))[0].day).toBe('Today')
    expect(until(e, new Date('2027-01-05T00:00:00Z'))).toBe('in 1 h')
  })
})
