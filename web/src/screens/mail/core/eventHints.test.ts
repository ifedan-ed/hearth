import { describe, expect, it } from 'vitest'
import { eventHints, fromMarkup, fromText } from './eventHints'

const received = new Date('2026-11-23T10:00:00Z') // a Monday
const tz = 'Africa/Lagos' // UTC+1, no DST

const ld = (json: unknown) => `<html><head><script type="application/ld+json">${JSON.stringify(json)}</script></head><body>Hi</body></html>`

describe('events in the text', () => {
  it('a date and a time in one sentence', () => {
    const [h] = fromText('Your booking LOS-LHR is confirmed', 'Flight SW 412 departs Lagos at 23:15 on 14 December and lands at 05:40.', received, tz)
    expect(h).toMatchObject({ title: 'Your booking LOS-LHR is confirmed', start: '2026-12-14T23:15', end: '2026-12-15T00:15', source: 'text' })
  })
  it('weekdays are the next one after the message', () => {
    const [h] = fromText('Appointment on Thursday at 10:30', 'Please arrive 15 minutes early.', received, tz)
    expect(h.start).toBe('2026-11-26T10:30')
  })
  it('12-hour times and month-first dates', () => {
    expect(fromText('Dinner', 'See you December 3rd at 7.30 pm!', received, tz)[0].start).toBe('2026-12-03T19:30')
    expect(fromText('Call', 'Can we talk tomorrow at 9am?', received, tz)[0].start).toBe('2026-11-24T09:00')
    expect(fromText('Plan', 'Kick-off 2027-01-12 14:00 in the main hall.', received, tz)[0].start).toBe('2027-01-12T14:00')
  })
  it('a date without a year in the past of this year means next year', () => {
    expect(fromText('Party', 'The party is on 10 January at 18:00.', received, tz)[0].start).toBe('2027-01-10T18:00')
  })
  it('no false events', () => {
    const quiet = [
      // A date without a time.
      'Payment is due by 5 December.',
      // A time without a date.
      'The shop opens at 9:00 every day.',
      // Numbers that are not times.
      'Your order 2026-114 contains 3 items costing 48,230.',
      // Ambiguous numeric dates are not read.
      'Meeting 03/04 at 10:00.',
      // A date in the past, stated with its year.
      'Last year on 3 March 2025 at 10:00 we met.',
    ]
    for (const text of quiet) expect(fromText('Hello', text, received, tz), text).toEqual([])
  })
  it('quoted history is ignored', () => {
    const text = 'Thanks, works for me.\n\nOn Mon, 23 Nov 2026, Ann wrote:\n> Shall we meet on 30 November at 15:00?'
    expect(fromText('Re: Meeting', text, received, tz)).toEqual([])
  })
})

describe('schema.org markup', () => {
  it('a flight with times in UTC becomes local wall time', () => {
    const [h] = fromMarkup(ld({
      '@context': 'http://schema.org', '@type': 'FlightReservation', reservationNumber: 'RXJ34P',
      reservationFor: { '@type': 'Flight', flightNumber: '412', airline: { '@type': 'Airline', iataCode: 'SW' },
        departureAirport: { '@type': 'Airport', iataCode: 'LOS', name: 'Murtala Muhammed' }, arrivalAirport: { '@type': 'Airport', iataCode: 'LHR' },
        departureTime: '2026-12-14T22:15:00Z', arrivalTime: '2026-12-15T05:40:00+00:00' },
    }), tz)
    expect(h).toMatchObject({ title: 'Flight SW 412 LOS → LHR', start: '2026-12-14T23:15', end: '2026-12-15T06:40', location: 'Murtala Muhammed', source: 'markup' })
  })
  it('a hotel gives check-in and check-out; @graph and arrays are read', () => {
    const hints = fromMarkup(ld({ '@graph': [{ '@type': 'LodgingReservation', checkinTime: '2026-12-15T15:00:00+01:00', checkoutTime: '2026-12-18T11:00:00+01:00', reservationFor: { '@type': 'LodgingBusiness', name: 'Harbour View Hotel', address: { streetAddress: '1 Marina', addressLocality: 'Lagos' } } }] }), tz)
    expect(hints.map((h) => h.title)).toEqual(['Harbour View Hotel check-in', 'Harbour View Hotel check-out'])
    expect(hints[0].location).toBe('Harbour View Hotel, 1 Marina, Lagos')
  })
  it('markup wins over the text; broken markup is ignored', () => {
    const html = ld({ '@type': 'EventReservation', reservationFor: { '@type': 'Event', name: 'Jazz night', startDate: '2026-12-05T20:00:00+01:00', location: { name: 'Terra Kulture' } } })
    expect(eventHints('Tickets', html, 'Doors open on 5 December at 19:00.', received, tz).map((h) => h.title)).toEqual(['Jazz night'])
    expect(fromMarkup('<script type="application/ld+json">{broken</script>', tz)).toEqual([])
  })
})

describe('deadlines', () => {
  it('a deadline is a moment to be reminded of, not a one-hour event', () => {
    for (const text of [
      'Your offer expires on 14 December at 17:00.',
      'Payment is due 5 December at 23:59.',
      'The deadline is this Friday at 12:00.',
      'Registration closes on 3 December at 18:00.',
      'Please reply by 2 December at 10:00.',
      'The sale ends tomorrow at 9pm.',
    ]) {
      const [h] = fromText('Reminder', text, received, tz)
      expect(h, text).toMatchObject({ kind: 'deadline' })
      expect(h.end, text).toBe(h.start)
    }
  })
  it('meetings and trips stay events', () => {
    for (const text of ['Shall we meet on 14 December at 19:30?', 'Flight departs at 23:15 on 14 December.', 'Pay by card at the door on 5 December at 19:00.', 'Long weekends: see you 4 December at 10:00.']) {
      expect(fromText('Plan', text, received, tz)[0], text).toMatchObject({ kind: 'event' })
    }
  })
})

describe('markup identifiers and meeting links', () => {
  it('a booking number becomes the UID; each hotel half gets its own', () => {
    const html = `<script type="application/ld+json">${JSON.stringify({
      '@context': 'http://schema.org', '@type': 'LodgingReservation', reservationNumber: 'H-778',
      reservationFor: { '@type': 'LodgingBusiness', name: 'Eko Hotel' }, checkinTime: '2026-12-20T14:00:00+01:00', checkoutTime: '2026-12-22T11:00:00+01:00',
    })}</script>`
    expect(fromMarkup(html, tz).map((h) => h.uid)).toEqual(['H-778-in', 'H-778-out'])
  })
  it("an online event's VirtualLocation is its meeting link, not its place", () => {
    const html = `<script type="application/ld+json">${JSON.stringify({
      '@context': 'https://schema.org', '@type': 'Event', name: 'Webinar', startDate: '2026-12-01T15:00:00Z',
      location: { '@type': 'VirtualLocation', url: 'https://us02web.zoom.us/j/123' },
    })}</script>`
    expect(fromMarkup(html, tz)[0]).toMatchObject({ url: 'https://us02web.zoom.us/j/123', location: '', kind: 'event' })
  })
  it('a name that is a value object is its text, and any other object none', () => {
    const at = (name: unknown) => fromMarkup(ld({ '@type': 'EventReservation', reservationFor: { '@type': 'Event', name, startDate: '2026-12-14T19:00:00', location: { name: { no: 'text' } } } }), tz)
    expect(at({ '@value': 'Concert', '@language': 'en' })[0]).toMatchObject({ title: 'Concert', location: '' })
    expect(at({ no: 'text' })[0].title).toBe('Event')
  })
  it('a time not written as ISO makes no suggestion, and no failure', () => {
    for (const startDate of ['December 14, 2026 7:00 PM', '14/12/2026 19:00', '+012026-12-14T19:00:00Z', '2026-99-99', 'soon']) {
      expect(fromMarkup(ld({ '@type': 'Event', name: 'Concert', startDate }), tz), startDate).toEqual([])
    }
  })
  it('reads a long message of nothing but openings in no time', () => {
    const start = performance.now()
    expect(fromMarkup('<script '.repeat(40_000), tz)).toEqual([])
    expect(fromMarkup('<script type="application/ld+json">'.repeat(10_000), tz)).toEqual([])
    expect(performance.now() - start).toBeLessThan(1000)
  })
})
