// What saving an edit changes: only what was typed. Names keep their
// particles and suffixes, tags their commas, and what someone else saved
// meanwhile stays.
import { expect, test } from 'vitest'
import { formOf, itemOf, namesText, parseNames, tagsOf } from './RecordEditor'
import type { CSL, CSLName } from './rapi'

const berg: CSLName = { family: 'Berg', given: 'J', 'non-dropping-particle': 'van den' }
const smith: CSLName = { family: 'Smith', given: 'John', suffix: 'Jr.' }
const plato: CSLName = { family: 'Plato' }
const who: CSLName = { literal: 'World Health Organization, Geneva' }

test('names left alone keep their own parts when another is corrected', () => {
  const was = [berg, smith, plato, who, { family: 'Oaks', given: 'A' }]
  const text = namesText(was)
  expect(text).toBe('van den Berg, J\nSmith, John, Jr.\nPlato\nWorld Health Organization, Geneva\nOaks, A')
  expect(parseNames(text.replace('Oaks', 'Oakes'), was)).toEqual([berg, smith, plato, who, { family: 'Oakes', given: 'A' }])
  // The name corrected keeps its particle and its suffix.
  expect(parseNames('van den Berg, Jan\nSmith, Jon, Jr.', was)).toEqual([{ ...berg, given: 'Jan' }, { ...smith, given: 'Jon' }])
  expect(parseNames('Doe, Jane\nA Group')).toEqual([{ family: 'Doe', given: 'Jane' }, { literal: 'A Group' }])
})

test('a tag with a comma stays one tag', () => {
  const was = ['Asthma', 'Diabetes Mellitus, Type 1']
  expect(tagsOf('Asthma, Diabetes Mellitus, Type 1, growth', was)).toEqual(['Asthma', 'Diabetes Mellitus, Type 1', 'growth'])
  expect(tagsOf('Diabetes Mellitus, growth', was)).toEqual(['Diabetes Mellitus', 'growth'])
})

test('only the fields changed are laid over the record as it is now', () => {
  const opened: CSL = { type: 'article-journal', title: 'Asthm', DOI: '10.1/old', volume: '3' }
  const initial = formOf(opened, [])
  const now: CSL = { ...opened, DOI: '10.1/right', author: [berg] }
  expect(itemOf(now, { ...initial, title: 'Asthma', volume: '' }, initial)).toEqual({ type: 'article-journal', title: 'Asthma', DOI: '10.1/right', author: [berg] })
})
