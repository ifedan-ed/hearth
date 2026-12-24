import { expect, it } from 'vitest'
import type { ScoreRow } from './iapi'
import { sorted } from './sorted'

const row = (name: string, average?: number): ScoreRow => ({ name, average, each: average === undefined ? {} : { 1: 6 - average }, sheets: [], wanted: 0, missing: [] })
const rows = [row('A', 3), row('B'), row('C', 4.5), row('D', 3)]
const names = (by: string, down: boolean) => sorted(rows, { by, down }).map((r) => r.name).join('')

it('sorts by a value both ways, those without one last', () => {
  expect([names('name', false), names('name', true), names('average', true), names('average', false), names('1', true)]).toEqual(['ABCD', 'DCBA', 'CADB', 'ADCB', 'ADCB'])
})
