import { describe, expect, it } from 'vitest'
import { scheduleState } from './state'

describe('scheduleState', () => {
  it('is on only with restic, a place and the schedule', () => {
    expect(scheduleState({ enabled: true, places: [1], settings: { schedule: true } })).toEqual({ on: true, label: 'On' })
  })
  it('says why nothing will run', () => {
    expect(scheduleState({ enabled: false, places: [1], settings: { schedule: true } })).toEqual({ on: false, label: 'Off on this server' })
    expect(scheduleState({ enabled: true, places: [], settings: { schedule: true } })).toEqual({ on: false, label: 'No place' })
    expect(scheduleState({ enabled: true, places: [1], settings: { schedule: false } })).toEqual({ on: false, label: 'Off' })
  })
})
