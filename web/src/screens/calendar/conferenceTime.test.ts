import { describe, expect, it } from 'vitest'
import { conferenceTimeError } from './conferenceTime'

describe('provider meeting times', () => {
  const zone = 'Europe/Berlin'
  const now = Date.UTC(2026, 0, 15, 9)

  it('requires positive duration and checks a new Zoom meeting against the actual start', () => {
    const start = '2026-01-15T10:00'
    const end = '2026-01-15T10:30'
    expect(conferenceTimeError(start, start, zone, false, now)).toContain('after the start')
    expect(conferenceTimeError(start, end, zone, false, now)).toBeUndefined()
    expect(conferenceTimeError(start, end, zone, true, now)).toContain('future')
    expect(conferenceTimeError(start, end, zone, true, now - 1)).toBeUndefined()
  })

  it('counts elapsed hours for Zoom, even across a clock change', () => {
    expect(conferenceTimeError('2026-01-16', '2026-01-17', zone, true, now)).toBeUndefined()
    expect(conferenceTimeError('2026-03-29', '2026-03-30', zone, true, now)).toBeUndefined()
    expect(conferenceTimeError('2026-10-25', '2026-10-26', zone, true, now)).toContain('24 hours')
    expect(conferenceTimeError('2026-10-25', '2026-10-26', zone, false, now)).toBeUndefined()
  })
})
