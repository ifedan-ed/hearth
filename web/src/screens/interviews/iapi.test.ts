import { describe, expect, it } from 'vitest'
import { linesOf, minutesOf, parsePeople, standing, wall, writePeople, zoneName, type Day, type MyItem } from './iapi'

describe('interview days', () => {
  it('reads people as they are pasted', () => {
    const people = [{ name: 'Amara Osei', email: 'amara@example.org' }, { name: 'Lucas Meyer', email: 'lucas@example.org' }, { name: 'Hana Sato', email: '' }]
    expect(parsePeople('Amara Osei, amara@example.org\n\nlucas@example.org\tLucas Meyer\n  Hana Sato  ')).toEqual(people)
    expect(parsePeople('Amara Osei <amara@example.org>')).toEqual(people.slice(0, 1))
    expect(parsePeople('"Haddad, Dr. Leila" <leila@example.org>,\nMeyer, Lucas <lucas@example.org>')).toEqual([
      { name: 'Haddad, Dr. Leila', email: 'leila@example.org' }, { name: 'Meyer, Lucas', email: 'lucas@example.org' }])
    expect(parsePeople(writePeople([{ name: 'Meyer, Lucas', email: 'lucas@example.org' }]))[0].name).toBe('Meyer, Lucas')
    expect(parsePeople(writePeople(people))).toEqual(people)
    expect(parsePeople('eve@example.org')).toEqual([{ name: 'eve', email: 'eve@example.org' }])
    expect(parsePeople(' \n,\n')).toEqual([])
  })

  it('writes a time field and reads it', () => {
    expect(wall(575)).toBe('09:35')
    expect(minutesOf('09:35')).toBe(575)
    expect(minutesOf('')).toBeNaN()
    expect(zoneName('America/New_York')).toBe('New York')
  })

  it('puts the day in order', () => {
    const e = (id: number, starts: number) => ({ id, starts, title: '', length: 20, who: 'everyone', video: false })
    const lines = linesOf({ rounds: [570, 690], events: [e(1, 540), e(2, 690)] } as unknown as Day)
    expect(lines.map((l) => ('event' in l ? `e${l.event.id}` : l.round))).toEqual(['e1', 0, 'e2', 1])
  })

  it('knows what a person can do now', () => {
    const at = (clock: string) => `2027-01-14T${clock}:00Z`
    const one = { start: at('10:00'), end: at('10:20'), opens: at('09:50'), closes: at('10:25') } as MyItem
    const now = (clock: string, x = one) => standing(x, Date.parse(at(clock)))
    expect([now('09:00'), now('09:20'), now('09:50'), now('10:24'), now('10:25')]).toEqual(['later', 'soon', 'open', 'open', 'past'])
    expect(now('10:21', { ...one, opens: undefined, closes: undefined })).toBe('past')
  })
})
