import { describe, expect, it } from 'vitest'
import { conferenceBinding, conferenceChoices, conferenceValue, type ConferenceList } from './conferences'
import { providerName } from './providers'

const id = 'a'.repeat(43)
const server = 'b'.repeat(64)
const enabled: ConferenceList = {
  scheduling: true, bigbluebutton: true, bigbluebuttonConnectionId: server,
  available: ['zoom'], connections: [{ provider: 'zoom', id, status: 'ready' }],
}

describe('meeting choices', () => {
  it('pins both the account and the server, without carrying a pin into ordinary appointments', () => {
    const values = conferenceChoices(enabled).map((c) => c.value)
    expect(values).toEqual(['new:zoom:' + id, 'new:bigbluebutton:' + server])
    expect(values.map(conferenceBinding)).toEqual([
      { conferenceProvider: 'zoom', conferenceConnectionId: id },
      { conferenceProvider: 'bigbluebutton', conferenceConnectionId: server },
    ])
    for (const other of ['talk', 'phone', 'place', 'link', 'plugnmeet']) {
      expect(JSON.stringify(conferenceBinding(other))).toBe('{}')
    }
    expect(conferenceValue('zoom')).not.toBe(values[0])
    expect(conferenceValue('zoom', 'c'.repeat(43))).not.toBe(values[0])
    expect(conferenceValue('bigbluebutton', 'c'.repeat(64))).not.toBe(values[1])
  })

  it('requires an enabled service, a ready account or server, and a working lobby', () => {
    expect(conferenceChoices({ ...enabled, scheduling: false })).toEqual([])
    expect(conferenceChoices({ ...enabled, available: ['unknown'], bigbluebutton: false })).toEqual([])
    for (const status of ['reconnect', 'unavailable', 'checking', 'refreshing', 'unknown']) {
      expect(conferenceChoices({ ...enabled, connections: [{ provider: 'zoom', id, status }] })[0].disabled).toBe(true)
    }
    expect(conferenceChoices({ ...enabled, connections: [] })[0].disabled).toBe(true)
    expect(conferenceChoices({ ...enabled, connections: [{ provider: 'zoom', id: 'short', status: 'ready' }] })[0].disabled).toBe(true)
    expect(conferenceChoices({ ...enabled, bigbluebuttonConnectionId: '' })[1].disabled).toBe(true)
    expect(providerName('unknown')).toBeUndefined()
    expect(providerName('plugnmeet')).toBe('plugNmeet')
  })
})
