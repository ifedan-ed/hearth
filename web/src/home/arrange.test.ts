import { describe, expect, it } from 'vitest'
import { arrange, noCustom, ordered, saved } from './arrange'

const reg = ['mail', 'events', 'tasks', 'files', 'notes'].map((id) => ({ id }))
const ids = (l: { id: string }[]) => l.map((s) => s.id)

describe('Home sections and Customize', () => {
  it('shows every section in the modules\' order before any choice', () => {
    expect(ids(arrange(reg, noCustom))).toEqual(['mail', 'events', 'tasks', 'files', 'notes'])
  })
  it('keeps the chosen order and leaves out the hidden', () => {
    expect(ids(arrange(reg, { custom: true, order: ['files', 'tasks', 'mail', 'events', 'notes'], hidden: ['mail'] }))).toEqual(['files', 'tasks', 'events', 'notes'])
  })
  it('puts a section added since the choice after its registry neighbour', () => {
    // The person ordered three; "events" and "notes" came later.
    expect(ids(arrange(reg, { custom: true, order: ['files', 'tasks', 'mail'], hidden: [] }))).toEqual(['files', 'notes', 'tasks', 'mail', 'events'])
    // A new first section has no neighbour before it: it leads.
    expect(ids(arrange(reg, { custom: true, order: ['tasks', 'events'], hidden: [] }))).toEqual(['mail', 'tasks', 'files', 'notes', 'events'])
  })
  it('ignores ids no module registers (a module removed or hidden)', () => {
    expect(ids(arrange(reg, { custom: true, order: ['gone', 'notes', 'mail'], hidden: ['also-gone'] }))).toEqual(['notes', 'mail', 'events', 'tasks', 'files'])
  })
  it('lists the hidden ones too for the dialog', () => {
    expect(ids(ordered(reg, { custom: true, order: ['notes'], hidden: ['mail'] }))).toContain('mail')
  })
  it('saves one layout\'s choice without losing the others\'', () => {
    const prev = { custom: true, order: ['devices', 'files', 'tasks'], hidden: ['activity', 'tasks'] }
    expect(saved(prev, ['files', 'tasks', 'notes'], ['notes', 'files', 'tasks'], ['files'])).toEqual({ order: ['notes', 'files', 'tasks', 'devices'], hidden: ['files', 'activity'] })
  })
})
