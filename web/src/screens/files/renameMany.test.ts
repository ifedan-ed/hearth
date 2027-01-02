import { describe, expect, it } from 'vitest'
import { initialRule, order, plan, split } from './renameMany'

const f = (name: string, isDir = false) => ({ name, isDir })

describe('renaming many', () => {
  it('splits off the extension only', () => {
    expect(split('a.tar.gz', false)).toEqual(['a.tar', '.gz'])
    expect(split('.hidden', false)).toEqual(['.hidden', ''])
    expect(split('Holiday.2026', true)).toEqual(['Holiday.2026', ''])
  })
  it('numbers with a pattern and keeps extensions', () => {
    const p = plan([f('IMG_1.JPG'), f('IMG_2.heic'), f('Trip', true)], { ...initialRule, pattern: 'Holiday {n}', start: 9, digits: 2 }, [])
    expect(p.map((x) => x.to)).toEqual(['Holiday 09.JPG', 'Holiday 10.heic', 'Holiday 11'])
    expect(p.every((x) => !x.problem)).toBe(true)
    expect(plan([f('a.jpg')], { ...initialRule, pattern: '{name} edited' }, [])[0].to).toBe('a edited.jpg')
  })
  it('finds and replaces in the name, not the extension', () => {
    const p = plan([f('IMG_0001.jpg'), f('img_0002.jpg')], { ...initialRule, mode: 'replace', find: 'img_', replace: 'Lagos ' }, [])
    expect(p.map((x) => x.to)).toEqual(['Lagos 0001.jpg', 'Lagos 0002.jpg'])
    const exact = plan([f('IMG_0001.jpg'), f('img_0002.jpg')], { ...initialRule, mode: 'replace', find: 'img_', replace: '', matchCase: true }, [])
    expect(exact.map((x) => x.to)).toEqual(['IMG_0001.jpg', '0002.jpg'])
    // Special characters are taken as they are.
    expect(plan([f('a (1).jpg')], { ...initialRule, mode: 'replace', find: ' (1)', replace: '' }, [])[0].to).toBe('a.jpg')
  })
  it('takes dollar signs as text', () => {
    expect(plan([f('A$$B.txt')], { ...initialRule, pattern: '{name} {n}' }, [])[0].to).toBe('A$$B 01.txt')
    expect(plan([f('a b.txt')], { ...initialRule, mode: 'replace', find: 'b', replace: '$& $$' }, [])[0].to).toBe('a $& $$.txt')
  })
  it('finds problems before anything is renamed', () => {
    const twice = plan([f('a.jpg'), f('b.jpg')], { ...initialRule, pattern: 'same' }, [])
    expect(twice.map((x) => x.problem)).toEqual(['Given twice', 'Given twice'])
    const taken = plan([f('a.jpg')], { ...initialRule, pattern: 'c' }, ['C.JPG'])
    expect(taken[0].problem).toBe('Already in the folder')
    expect(plan([f('a.jpg')], { ...initialRule, pattern: ' ' }, [])[0].problem).toBe('No name')
    expect(plan([f('a.jpg')], { ...initialRule, pattern: 'x/y' }, [])[0].problem).toBe('No / or \\ in names')
  })
  it('orders renames that swap names', () => {
    // b takes a's name, a takes c's (free): a first, then b.
    const steps = plan([f('b.jpg'), f('a.jpg')], { ...initialRule, mode: 'replace', find: '', replace: '' }, [])
    steps[0].to = 'a.jpg'
    steps[1].to = 'c.jpg'
    expect(order(steps).map((s) => [s.from, s.to])).toEqual([['a.jpg', 'c.jpg'], ['b.jpg', 'a.jpg']])
    // A cycle goes through a name aside.
    const cyc = plan([f('a.jpg'), f('b.jpg')], initialRule, [])
    cyc[0].to = 'b.jpg'
    cyc[1].to = 'a.jpg'
    const o = order(cyc)
    expect(o).toHaveLength(3)
    expect(o[0].to).toMatch(/^a\.jpg\.renaming-/)
    expect(o.slice(1).map((s) => s.to)).toEqual(['a.jpg', 'b.jpg'])
  })
})
