import { describe, expect, it } from 'vitest'
import { withUnshown } from '../screens/settings/unshown'
import { arrange, shown } from './appOrder'

const apps = ['home', 'mail', 'calendar', 'files', 'notes', 'deck', 'teams'].map((id) => ({ id }))
const ids = (xs: { id: string }[]) => xs.map((x) => x.id)

describe('the apps in a stored order', () => {
  it('the registry order when nothing is stored', () => {
    expect(ids(arrange(apps))).toEqual(ids(apps))
    expect(ids(arrange(apps, { order: null, hidden: null }))).toEqual(ids(apps))
  })
  it('the stored order', () => {
    const order = ['files', 'home', 'teams', 'mail', 'calendar', 'notes', 'deck']
    expect(ids(arrange(apps, { order, hidden: [] }))).toEqual(order)
  })
  it('an app the list does not name goes after its neighbour in the registry', () => {
    // deck is new: it follows notes, wherever notes was put.
    expect(ids(arrange(apps, { order: ['notes', 'home', 'mail', 'calendar', 'files', 'teams'], hidden: [] })))
      .toEqual(['notes', 'deck', 'home', 'mail', 'calendar', 'files', 'teams'])
    // home is new and first in the registry: it leads.
    expect(ids(arrange(apps, { order: ['mail', 'calendar', 'files', 'notes', 'deck', 'teams'], hidden: [] }))[0]).toBe('home')
    // two new neighbours keep their own order.
    expect(ids(arrange(apps, { order: ['home', 'mail', 'calendar', 'files', 'teams'], hidden: [] })))
      .toEqual(['home', 'mail', 'calendar', 'files', 'notes', 'deck', 'teams'])
  })
  it('skips ids that are no app, and ones named twice', () => {
    expect(ids(arrange(apps.slice(0, 3), { order: ['gone', 'mail', 'mail', 'home', 'calendar'], hidden: [] }))).toEqual(['mail', 'home', 'calendar'])
  })
  it('leaves hidden apps out', () => {
    expect(ids(shown(apps, { order: [], hidden: ['deck', 'gone'] }))).not.toContain('deck')
    expect(shown(apps)).toBe(apps)
  })
  it('keeps the place of an app the person was not shown', () => {
    const stored = ['home', 'mail', 'teams', 'spaces', 'pdf']
    // Spaces is not this person's: it stays after Teams, wherever Teams went.
    expect(withUnshown(['teams', 'home', 'mail', 'pdf'], stored)).toEqual(['teams', 'spaces', 'home', 'mail', 'pdf'])
    expect(withUnshown(['home', 'pdf', 'mail', 'teams'], stored)).toEqual(['home', 'pdf', 'mail', 'teams', 'spaces'])
    // Nothing before it in the stored order: it leads. Two in a row keep their order.
    expect(withUnshown(['mail'], ['spaces', 'deck', 'mail'])).toEqual(['spaces', 'deck', 'mail'])
    expect(withUnshown(['mail', 'home'], [])).toEqual(['mail', 'home'])
  })
})
