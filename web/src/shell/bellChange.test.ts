import { describe, expect, it } from 'vitest'
import { applyChange } from './bellChange'

const at = '2026-12-10T10:00:00Z'
const list = () => [
  { id: 3, kind: 'share', subject: 'three', link: '/files', createdAt: at },
  { id: 2, kind: 'share', subject: 'two', link: '/files', createdAt: at, readAt: '2026-12-09T08:00:00Z' },
  { id: 1, kind: 'share', subject: 'one', link: '/files', createdAt: at },
]

describe('a change to the notifications made in another tab or app', () => {
  it('one read elsewhere loses its mark, the others keep theirs', () => {
    const out = applyChange(list(), { t: 'read', id: 3, unread: 1 }, at)
    expect(out.map((x) => !!x.readAt)).toEqual([true, true, false])
    // What was read before keeps its own time.
    expect(out[1].readAt).toBe('2026-12-09T08:00:00Z')
  })
  it('all read elsewhere', () => {
    expect(applyChange(list(), { t: 'read', unread: 0 }, at).every((x) => x.readAt)).toBe(true)
  })
  it('one dismissed elsewhere leaves the list', () => {
    expect(applyChange(list(), { t: 'removed', id: 2, unread: 2 }, at).map((x) => x.id)).toEqual([3, 1])
  })
  it('cleared elsewhere: all, or only up to the newest one that was listed there', () => {
    expect(applyChange(list(), { t: 'cleared', unread: 0 }, at)).toEqual([])
    expect(applyChange(list(), { t: 'cleared', through: 2, unread: 1 }, at).map((x) => x.id)).toEqual([3])
  })
  it('some read or removed elsewhere, however many: exactly those', () => {
    const many = Array.from({ length: 100 }, (_, i) => ({ id: 100 - i, kind: 'share', subject: '', link: '/', createdAt: at }))
    const ids = many.map((x) => x.id).filter((id) => id % 10)
    expect(applyChange(many, { t: 'removed', id: 99, ids, unread: 10 }, at).map((x) => x.id)).toEqual([100, 90, 80, 70, 60, 50, 40, 30, 20, 10])
    expect(applyChange(many, { t: 'read', id: 99, ids, unread: 10 }, at).filter((x) => !x.readAt)).toHaveLength(10)
  })
})
