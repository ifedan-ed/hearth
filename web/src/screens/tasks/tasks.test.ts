import { describe, expect, it } from 'vitest'
import { matches, birthdayText } from '../contacts/capi'
import { repeatText } from './QuickAdd'
import { alarmLabel, dayKey, groupRows, momentTrigger, priorityName, sectionsOf, dueLabel, overdue, priorityLevel, subtasksOf, tree, type Task } from './tapi'

const t = (uid: string, extra: Partial<Task> = {}): Task => ({ list: 1, uri: uid + '.ics', etag: 'e', uid, summary: uid, status: 'NEEDS-ACTION', priority: 0, percent: 0, categories: [], ...extra })

describe('task tree', () => {
  it('finds all affected descendants across a completed parent, ignoring other lists and cycles', () => {
    const parent = t('a', { parent: 'c' })
    const all = [parent, t('b', { parent: 'a', status: 'COMPLETED' }), t('c', { parent: 'b' }), t('d', { parent: 'a', list: 2 })]
    expect(subtasksOf(all, parent).map((child) => child.uid)).toEqual(['b', 'c'])
  })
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

describe('Todoist parts', () => {
  it('groups rows by day or section, subtasks with their parent', () => {
    const rows = tree([t('a', { section: 'Phone', order: 1 }), t('b', { parent: 'a' }), t('c', { order: 2 }), t('d', { section: 'Shop', order: 3 })], 'manual', false)
    const g = groupRows(rows, (x) => x.section ?? '', ['', 'Shop', 'Phone'])
    expect([...g].map(([k, r]) => `${k}:${r.map((n) => n.task.uid).join('')}`)).toEqual([':c', 'Shop:d', 'Phone:ab'])
    expect(dayKey(t('x', { due: '2026-12-05' }))).toBe('2026-12-05')
  })
  it('lists sections in the list order, then those only tasks name', () => {
    expect(sectionsOf(['B', 'A'], [t('x', { section: 'C' }), t('y', { section: 'A' })])).toEqual(['B', 'A', 'C'])
  })
  it('says repeats, reminders and priorities in words', () => {
    expect(repeatText('FREQ=WEEKLY;BYDAY=MO,TU,WE,TH,FR')).toBe('Every weekday')
    expect(repeatText('FREQ=WEEKLY;INTERVAL=2;BYDAY=MO,FR')).toBe('Every 2 weeks on Mon, Fri')
    expect(repeatText('FREQ=MONTHLY;BYMONTHDAY=15')).toBe('Every month on day 15')
    expect(alarmLabel({ action: 'DISPLAY', trigger: '-PT15M', relatedEnd: true })).toBe('15 minutes before')
    expect(alarmLabel({ action: 'DISPLAY', trigger: 'PT0S', relatedEnd: true })).toBe('At due time')
    expect(momentTrigger('2026-12-03T09:00')).toMatch(/^20261203T\d{6}Z$/)
    expect([1, 5, 9, 0].map(priorityName)).toEqual(['Priority 1', 'Priority 2', 'Priority 3', 'Priority 4'])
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
