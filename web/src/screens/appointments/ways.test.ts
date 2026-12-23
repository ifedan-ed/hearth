import { describe, expect, it } from 'vitest'
import { newRules, type Rules } from './aapi'
import { draft, holds, move, readWays, rowKey, rowsOf, withServices, writeWays } from './ways'

const base = newRules('UTC', [1])
const id = 'A'.repeat(43)

describe('ways to meet', () => {
  it('reads a page with one way and writes the same page back', () => {
    const pages: Partial<Rules>[] = [
      {}, { location: 'Room 4' }, { link: 'https://meet.example.net/a', location: 'Room 4' }, { talkMeeting: true }, { plugNmeet: true, location: 'Room 4' }, { plugNmeet: true, plugNmeetRecording: true },
      { callback: true }, { conferenceProvider: 'zoom', conferenceConnectionId: id }, { conferenceProvider: 'bigbluebutton', conferenceConnectionId: id, plugNmeetRecording: true },
    ]
    for (const p of pages) {
      const rules = { ...base, callback: false, plugNmeet: false, ...p }
      expect(writeWays(rules, rowsOf(rules))).toEqual(rules)
      expect(readWays(rules)).toHaveLength(Object.keys(p).length ? 1 : 0)
    }
  })

  it('writes several ways in the order they stand in', () => {
    let rows = withServices(rowsOf(base), [{ provider: 'zoom', value: 'new:zoom:' + id, label: 'Zoom', disabled: false }])
    expect(rows.map((x) => rowKey(x.way))).toEqual(['place', 'call', 'callMe', 'talk', 'plugnmeet', 'zoom', 'link'])
    rows = rows.map((x) => ({ ...x, on: ['place', 'call', 'zoom'].includes(rowKey(x.way)) }))
    // Past the ways not offered, to the one before it that is.
    rows = move(rows, 'zoom', -1)
    rows = move(rows, 'place', -1)
    const out = writeWays({ ...base, talkMeeting: true }, rows)
    expect(out.meet?.map(rowKey)).toEqual(['place', 'zoom', 'call'])
    expect(out).toMatchObject({ talkMeeting: false, location: '', link: '' })
    expect(readWays(out)).toEqual(out.meet)
    expect(rowsOf(out).filter((x) => x.on)).toHaveLength(3)
  })

  it('offers waiting only where Hearth holds the visitors, and tells the preview', () => {
    const conference = (provider: string) => ({ kind: 'conference' as const, provider })
    expect([{ kind: 'talk' as const }, { kind: 'plugnmeet' as const }, conference('jitsi'), conference('bigbluebutton')].every(holds)).toBe(true)
    expect([{ kind: 'place' as const }, { kind: 'link' as const }, ...['zoom', 'google_meet', 'teams', 'webex'].map(conference)].some(holds)).toBe(false)
    const rules: Rules = { ...base, talkMeeting: true, visitorsWait: true }
    expect(writeWays(rules, rowsOf(rules)).visitorsWait).toBe(true)
    expect(JSON.parse(draft('Clinic', rules, rowsOf(rules))).rules.visitorsWait).toBe(true)
  })

  it('keeps links, numbers and accounts out of the preview, and it short', () => {
    const rules: Rules = { ...base, description: 'x'.repeat(5000), overrides: Array.from({ length: 300 }, (_, i) => ({ date: `2999-01-${i}`, hours: [{ from: '09:00', to: '17:00' }] })),
      meet: [{ kind: 'link', link: 'https://secret.example' }, { kind: 'callMe', phone: '+44 20 7946 0000' }, { kind: 'conference', provider: 'zoom', connectionId: id }] }
    const d = draft('Clinic', rules, rowsOf(rules))
    for (const secret of ['secret', '7946', id]) expect(d).not.toContain(secret)
    expect(encodeURIComponent(d).length).toBeLessThan(7000)
    expect(JSON.parse(d).rules.meet.map((w: { kind: string }) => w.kind)).toEqual(['link', 'callMe', 'conference'])
  })
})
