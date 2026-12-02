import { describe, expect, it } from 'vitest'
import { matches, birthdayText } from '../contacts/capi'
import { dueLabel, overdue, priorityLevel, tree, type Task } from './tapi'

const t = (uid: string, extra: Partial<Task> = {}): Task => ({ list: 1, uri: uid + '.ics', etag: 'e', uid, summary: uid, status: 'NEEDS-ACTION', priority: 0, percent: 0, categories: [], ...extra })

describe('task tree', () => {
  it('nests subtasks under their parent, any depth, siblings sorted', () => {
    const rows = tree([t('c', { parent: 'a', order: 2 }), t('a', { order: 1 }), t('b', { parent: 'a', order: 1 }), t('d', { parent: 'b' }), t('z', { order: 5 })], 'manual', false)
    expect(rows.map((r) => `${r.task.uid}${r.depth}`)).toEqual(['a0', 'b1', 'd2', 'c1', 'z0'])
    expect(rows[0].children).toBe(2)
  })
  it('hides finished tasks but keeps a finished parent with open subtasks', () => {
    const rows = tree([t('a', { status: 'COMPLETED' }), t('b', { parent: 'a' }), t('c', { status: 'COMPLETED' })], 'manual', true)
    expect(rows.map((r) => r.task.uid)).toEqual(['a', 'b'])
  })
  it('a subtask whose parent is elsewhere is a top-level row; loops do not hang', () => {
    expect(tree([t('a', { parent: 'gone' })], 'due', false).map((r) => r.depth)).toEqual([0])
    expect(tree([t('a', { parent: 'b' }), t('b', { parent: 'a' })], 'due', false).length).toBeLessThanOrEqual(2)
  })
  it('sorts by due date, then importance', () => {
    const rows = tree([t('late', { due: '2026-12-20' }), t('none'), t('soon', { due: '2026-12-01' }), t('soon2', { due: '2026-12-01', priority: 1 })], 'due', false)
    expect(rows.map((r) => r.task.uid)).toEqual(['soon2', 'soon', 'late', 'none'])
  })
})

describe('task dates', () => {
  it('a day is overdue only after it ends', () => {
    const now = new Date(2026, 10, 30, 18, 0)
    expect(overdue(t('a', { due: '2026-11-30' }), now)).toBe(false)
    expect(overdue(t('a', { due: '2026-11-29' }), now)).toBe(true)
    expect(overdue(t('a', { due: '2026-11-29', status: 'COMPLETED' }), now)).toBe(false)
    expect(dueLabel('2026-11-30', now)).toBe('Today')
    expect(dueLabel('2026-12-01', now)).toBe('Tomorrow')
  })
  it('groups importance', () => {
    expect([1, 4, 5, 6, 9, 0].map(priorityLevel)).toEqual(['high', 'high', 'medium', 'low', 'low', ''])
  })
})

describe('contacts', () => {
  const c = { book: 1, uri: 'a', etag: 'e', fn: 'Grace Hopper', sortKey: 'grace hopper', email: 'grace@navy.example', phone: '+1 555 0100', groups: ['Navy'], hasPhoto: false }
  it('search finds every word anywhere, phone digits too', () => {
    expect(matches(c, 'grace navy')).toBe(true)
    expect(matches(c, '5550100')).toBe(true)
    expect(matches(c, 'ada')).toBe(false)
  })
  it('birthdays with and without a year', () => {
    expect(birthdayText('1906-12-09')).toMatch(/1906/)
    expect(birthdayText('--12-09')).not.toMatch(/\d{4}/)
  })
})
