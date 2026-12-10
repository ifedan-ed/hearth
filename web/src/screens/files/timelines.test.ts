import { beforeEach, describe, expect, it } from 'vitest'
import { choose, isTimeline, loadMarks, saveMarks, settle } from './timelines'

describe('Timeline folders', () => {
  beforeEach(() => localStorage.clear())

  it('is kept by the folder, not its path', () => {
    const list = choose([], '/Trip', 7, true)
    expect(isTimeline(list, '/Trip', 7)).toBe(true)
    // Renamed: the same folder under a new path.
    expect(isTimeline(list, '/Journey', 7)).toBe(true)
    const moved = settle(list, '/Journey', 7)!
    expect(moved).toEqual([{ id: 7, path: '/Journey' }])
    // A new folder given the old name is another folder.
    expect(isTimeline(moved, '/Trip', 9)).toBe(false)
    expect(isTimeline(list, '/Trip', 9)).toBe(false)
  })

  it('answers by path before the folder is read', () => {
    const list = [{ id: 7, path: '/Trip' }]
    expect(isTimeline(list, '/Trip', null)).toBe(true)
    expect(isTimeline(list, '/Docs', null)).toBe(false)
  })

  it('ties a path kept before ids to the folder when it is opened', () => {
    localStorage.setItem('hearth-files-timelines', JSON.stringify(['/Holiday', 5, { id: 'x' }]))
    const list = loadMarks()
    expect(list).toEqual([{ id: 0, path: '/Holiday' }])
    expect(isTimeline(list, '/Holiday', 3)).toBe(true)
    expect(settle(list, '/Holiday', 3)).toEqual([{ id: 3, path: '/Holiday' }])
    expect(settle([{ id: 3, path: '/Holiday' }], '/Holiday', 3)).toBeNull()
  })

  it('drops the folder when another view is chosen, and keeps fifty', () => {
    let list = choose([], '/A', 1, true)
    list = choose(list, '/A', 1, false)
    expect(list).toEqual([])
    for (let i = 1; i <= 60; i++) list = choose(list, '/F' + i, i, true)
    expect(list).toHaveLength(50)
    expect(list[0]).toEqual({ id: 60, path: '/F60' })
    saveMarks(list)
    expect(loadMarks()).toEqual(list)
  })
})
