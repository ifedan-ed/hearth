import { describe, expect, it } from 'vitest'
import { localInput, presets } from './when'

// Local times: the test runs in whatever zone the machine has, and the
// presets are wall-clock times in that zone.
const at = (s: string) => new Date(s)
const labels = (kind: Parameters<typeof presets>[0], now: string) => presets(kind, at(now)).map((p) => `${p.label} ${localInput(p.at)}`)

describe('time presets', () => {
  it('snooze on a Tuesday morning', () => {
    expect(labels('snooze', '2026-11-24T09:20:00')).toEqual([
      'Later today 2026-11-24T12:00', 'Tomorrow 2026-11-25T08:00', 'This weekend 2026-11-28T08:00', 'Next week 2026-11-30T08:00',
    ])
  })
  it('snooze late on a Saturday: no "later today", no "this weekend"', () => {
    expect(labels('snooze', '2026-11-28T19:00:00')).toEqual(['Tomorrow 2026-11-29T08:00', 'Next week 2026-11-30T08:00'])
  })
  it('send later on a Friday offers Monday', () => {
    expect(labels('send', '2026-11-27T16:00:00')).toEqual([
      'Tomorrow morning 2026-11-28T08:00', 'Tomorrow afternoon 2026-11-28T13:00', 'Monday morning 2026-11-30T08:00',
    ])
  })
  it('send later on a Sunday: Monday is tomorrow, not offered twice', () => {
    expect(labels('send', '2026-11-29T10:00:00').length).toBe(2)
  })
  it('reminders at nine', () => {
    expect(labels('remind', '2026-12-31T22:00:00')[0]).toBe('Tomorrow 2027-01-01T09:00')
    expect(labels('remind', '2026-12-31T22:00:00')[3]).toBe('In a week 2027-01-07T09:00')
  })
})
