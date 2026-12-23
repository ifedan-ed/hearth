import { describe, expect, it } from 'vitest'
import { readCsv } from './csv'

describe('readCsv', () => {
  it('reads quoted fields, their commas, quotes and line ends', () => {
    expect(readCsv('name,note\r\n"Okafor, Sam","said ""yes""\nand left"\r\nAna,\r\n')).toEqual({
      rows: [['name', 'note'], ['Okafor, Sam', 'said "yes"\nand left'], ['Ana', '']], more: false,
    })
  })
  it('finds tabs and semicolons, also beside commas in a number', () => {
    expect(readCsv('a\tb\n1\t2').rows).toEqual([['a', 'b'], ['1', '2']])
    expect(readCsv('item;cost\nrent;1,200').rows[1]).toEqual(['rent', '1,200'])
  })
  it('stops at the bound of rows and of cells, and says there is more', () => {
    const big = 'a,b\n' + '1,2\n'.repeat(5000)
    expect(readCsv(big)).toMatchObject({ more: true })
    expect(readCsv(big).rows).toHaveLength(1000)
    expect(readCsv(big, 1000, 10).rows).toHaveLength(5)
    expect(readCsv('a,'.repeat(50_000)).more).toBe(true)
    expect(readCsv('"never closed' + 'x'.repeat(300_000)).rows[0][0].length).toBeLessThan(100_002)
  })
  it('keeps a last line without an end, and an empty file', () => {
    expect(readCsv('a\nb').rows).toEqual([['a'], ['b']])
    expect(readCsv('')).toEqual({ rows: [], more: false })
  })
})
