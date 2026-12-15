import { describe, expect, it } from 'vitest'
import { scheduleState } from './state'

describe('scheduleState', () => {
  it('is on only with restic, a target and the schedule', () => {
    expect(scheduleState({ enabled: true, settings: { kind: 's3', schedule: true } })).toEqual({ on: true, label: 'On' })
  })
  it('says why nothing will run', () => {
    expect(scheduleState({ enabled: false, settings: { kind: 's3', schedule: true } })).toEqual({ on: false, label: 'Off on this server' })
    expect(scheduleState({ enabled: true, settings: { kind: '', schedule: true } })).toEqual({ on: false, label: 'No target' })
    expect(scheduleState({ enabled: true, settings: { kind: 'local', schedule: false } })).toEqual({ on: false, label: 'Off' })
  })
})
